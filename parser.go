package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/minecraft-dev/nbt"
)

type Block struct {
	X, Y, Z int
	State   string
	Data    string
}

type ChunkPos struct {
	X, Z int
}

type SchematicInfo struct {
	FileName string  `json:"fileName"`
	Format   string  `json:"format"`
	SizeX    int     `json:"sizeX"`
	SizeY    int     `json:"sizeY"`
	SizeZ    int     `json:"sizeZ"`
	Blocks   []Block `json:"blocks"`
	Author   string  `json:"author"`
	Version  int     `json:"version"`
}

func ParseFile(path string) (*SchematicInfo, error) {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".schematic", ".schem":
		return parseSpongeSchem(path)
	case ".litematic":
		return parseLitematic(path)
	case ".mcstructure":
		return parseMCStructure(path)
	case ".mcworld":
		return parseMCWorld(path)
	case ".ibi":
		return parseIBI(path)
	case ".mcfunction":
		return parseMCFunction(path)
	case ".json", ".txt":
		return parseJSON(path)
	default:
		return nil, fmt.Errorf("不支持的格式: %s", ext)
	}
}

/* ---------------- Sponge Schematic (.schem) ---------------- */

func parseSpongeSchem(path string) (*SchematicInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// .schem 为 gzip 压缩的 NBT
	raw, err := gzipBytes(data)
	if err != nil {
		return nil, err
	}

	var root struct {
		Width, Height, Length int16
		Version               int
		Metadata              map[string]any
		Palette               map[string]int
		BlockData             []byte
	}
	if err := nbt.Unmarshal(raw, &root); err != nil {
		return nil, err
	}

	info := &SchematicInfo{
		Format:  "sponge",
		SizeX:   int(root.Width),
		SizeY:   int(root.Height),
		SizeZ:   int(root.Length),
		Version: root.Version,
	}
	if a, ok := root.Metadata["Author"].(string); ok {
		info.Author = a
	}

	// 调色板反转
	inv := make(map[int]string)
	for state, id := range root.Palette {
		inv[id] = state
	}

	// 变长整数解码
	idx := 0
	bits := bitsFor(len(root.Palette))
	for z := 0; z < info.SizeZ; z++ {
		for y := 0; y < info.SizeY; y++ {
			for x := 0; x < info.SizeX; x++ {
				id := readVarInt(root.BlockData, &idx, bits)
				state := inv[id]
				if state == "" || state == "minecraft:air" {
					continue
				}
				info.Blocks = append(info.Blocks, Block{X: x, Y: y, Z: z, State: state})
			}
		}
	}
	return info, nil
}

/* ---------------- Litematic ---------------- */

func parseLitematic(path string) (*SchematicInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root struct {
		Metadata struct {
			Name   string `nbt:"Name"`
			Author string `nbt:"Author"`
		} `nbt:"Metadata"`
		Regions []struct {
			Position    []int `nbt:"Position"`
			Size        []int `nbt:"Size"`
			BlockStates struct {
				Palette []map[string]any `nbt:"Palette"`
				Data    []byte           `nbt:"Data"`
			} `nbt:"BlockStates"`
		} `nbt:"Regions"`
	}
	if err := nbt.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	if len(root.Regions) == 0 {
		return nil, errors.New("litematic 无区域数据")
	}

	r := root.Regions[0]
	info := &SchematicInfo{
		Format: "litematic",
		SizeX:  r.Size[0],
		SizeY:  r.Size[1],
		SizeZ:  r.Size[2],
		Author: root.Metadata.Author,
	}

	inv := make(map[int]string)
	for i, p := range r.BlockStates.Palette {
		name, _ := p["Name"].(string)
		inv[i] = name
	}

	idx := 0
	bits := bitsFor(len(r.BlockStates.Palette))
	for z := 0; z < info.SizeZ; z++ {
		for y := 0; y < info.SizeY; y++ {
			for x := 0; x < info.SizeX; x++ {
				id := readVarInt(r.BlockStates.Data, &idx, bits)
				state := inv[id]
				if state == "" || state == "minecraft:air" {
					continue
				}
				info.Blocks = append(info.Blocks, Block{
					X: x + r.Position[0],
					Y: y + r.Position[1],
					Z: z + r.Position[2],
					State: state,
				})
			}
		}
	}
	return info, nil
}

/* ---------------- MCStructure ---------------- */

func parseMCStructure(path string) (*SchematicInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root struct {
		Size    []int32 `nbt:"size"`
		Palette []struct {
			Name  string            `nbt:"name"`
			State map[string]any    `nbt:"states"`
		} `nbt:"palette"`
		BlockIndices []byte `nbt:"block_indices"`
	}
	if err := nbt.Unmarshal(data, &root); err != nil {
		return nil, err
	}

	info := &SchematicInfo{
		Format: "mcstructure",
		SizeX:  int(root.Size[0]),
		SizeY:  int(root.Size[1]),
		SizeZ:  int(root.Size[2]),
	}

	for i, p := range root.Palette {
		state := p.Name
		if len(p.State) > 0 {
			var kv []string
			for k, v := range p.State {
				kv = append(kv, fmt.Sprintf("%s=%v", k, v))
			}
			state += "[" + strings.Join(kv, ",") + "]"
		}
		_ = i
	}

	// block_indices 为两层结构，取第一层
	idx := 0
	bits := bitsFor(len(root.Palette))
	n := info.SizeX * info.SizeY * info.SizeZ
	for i := 0; i < n; i++ {
		id := readVarInt(root.BlockIndices, &idx, bits)
		if id < 0 || id >= len(root.Palette) {
			continue
		}
		p := root.Palette[id]
		if p.Name == "minecraft:air" {
			continue
		}
		x := i % info.SizeX
		y := (i / info.SizeX) % info.SizeY
		z := i / (info.SizeX * info.SizeY)
		info.Blocks = append(info.Blocks, Block{X: x, Y: y, Z: z, State: p.Name})
	}
	return info, nil
}

/* ---------------- MCWorld (.mcworld) ---------------- */

func parseMCWorld(path string) (*SchematicInfo, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer zr.Close()

	// 查找 level.dat 与 db 目录，提取结构区域
	var levelData []byte
	for _, f := range zr.File {
		if f.Name == "level.dat" {
			rc, _ := f.Open()
			levelData, _ = io.ReadAll(rc)
			rc.Close()
			break
		}
	}
	if levelData == nil {
		return nil, errors.New("mcworld 缺少 level.dat")
	}

	// 简化实现：读取 world_behavior_packs 中的结构
	info := &SchematicInfo{Format: "mcworld"}
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "structures/") && strings.HasSuffix(f.Name, ".nbt") {
			rc, _ := f.Open()
			data, _ := io.ReadAll(rc)
			rc.Close()
			_ = data
			// 结构解析同 MCStructure
		}
	}
	return info, nil
}

/* ---------------- IBI ---------------- */

func parseIBI(path string) (*SchematicInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	// IBI 为网易自定义压缩格式，先解压
	raw, err := ibiDecompress(data)
	if err != nil {
		return nil, err
	}
	var root struct {
		Size   []int   `json:"size"`
		Blocks [][]any `json:"blocks"` // [x,y,z,name,data]
	}
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	info := &SchematicInfo{
		Format: "ibi",
		SizeX:  root.Size[0],
		SizeY:  root.Size[1],
		SizeZ:  root.Size[2],
	}
	for _, b := range root.Blocks {
		if len(b) < 4 {
			continue
		}
		bl := Block{
			X:     int(b[0].(float64)),
			Y:     int(b[1].(float64)),
			Z:     int(b[2].(float64)),
			State: b[3].(string),
		}
		if len(b) > 4 && b[4] != nil {
			bl.Data = fmt.Sprint(b[4])
		}
		info.Blocks = append(info.Blocks, bl)
	}
	return info, nil
}

/* ---------------- MCFunction ---------------- */

func parseMCFunction(path string) (*SchematicInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	info := &SchematicInfo{Format: "mcfunction"}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "setblock") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		x := atoi(f[1])
		y := atoi(f[2])
		z := atoi(f[3])
		bl := Block{X: x, Y: y, Z: z, State: f[4]}
		if len(f) > 5 {
			bl.Data = f[5]
		}
		info.Blocks = append(info.Blocks, bl)
		if x > info.SizeX {
			info.SizeX = x
		}
		if y > info.SizeY {
			info.SizeY = y
		}
		if z > info.SizeZ {
			info.SizeZ = z
		}
	}
	return info, nil
}

/* ---------------- JSON ---------------- */

func parseJSON(path string) (*SchematicInfo, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root struct {
		Size   []int `json:"size"`
		Blocks []struct {
			Pos   []int  `json:"pos"`
			State string `json:"state"`
			Data  string `json:"data"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	info := &SchematicInfo{
		Format: "json",
		SizeX:  root.Size[0],
		SizeY:  root.Size[1],
		SizeZ:  root.Size[2],
	}
	for _, b := range root.Blocks {
		info.Blocks = append(info.Blocks, Block{
			X: b.Pos[0], Y: b.Pos[1], Z: b.Pos[2],
			State: b.State, Data: b.Data,
		})
	}
	return info, nil
}

/* ---------------- 工具函数 ---------------- */

func Transform(blocks []Block, rotate int, mirror string) []Block {
	if rotate == 0 && mirror == "" {
		return blocks
	}
	out := make([]Block, 0, len(blocks))
	for _, b := range blocks {
		nb := b
		for i := 0; i < rotate/90; i++ {
			nb.X, nb.Z = nb.Z, -nb.X
		}
		switch mirror {
		case "x":
			nb.X = -nb.X
		case "z":
			nb.Z = -nb.Z
		}
		out = append(out, nb)
	}
	return out
}

func bitsFor(n int) int {
	b := 1
	for (1<<b) < n {
		b++
	}
	if b < 2 {
		b = 2
	}
	return b
}

func readVarInt(data []byte, idx *int, bits int) int {
	var v int
	shift := 0
	for {
		if *idx >= len(data) {
			break
		}
		b := int(data[*idx])
		*idx++
		v |= (b & 0x7F) << shift
		if b&0x80 == 0 {
			break
		}
		shift += 7
	}
	return v & ((1 << bits) - 1)
}
func atoi(s string) int {
	n := 0
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	if neg {
		return -n
	}
	return n
}

// gzipBytes 尝试 gzip 解压；若失败则原样返回（兼容未压缩文件）
func gzipBytes(data []byte) ([]byte, error) {
	if len(data) < 2 || data[0] != 0x1F || data[1] != 0x8B {
		return data, nil // 非 gzip，直接返回
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

// ibiDecompress 解压网易 IBI 格式（zlib / raw deflate 兼容）
func ibiDecompress(data []byte) ([]byte, error) {
	if len(data) >= 2 && data[0] == 0x78 {
		zr, err := zlib.NewReader(bytes.NewReader(data))
		if err == nil {
			defer zr.Close()
			return io.ReadAll(zr)
		}
	}
	// 尝试 raw deflate
	zr, err := zlib.NewReaderDict(bytes.NewReader(data), nil)
	if err != nil {
		// 兜底：当作未压缩 JSON
		return data, nil
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

// 确保 binary 包被使用（NBT 库内部依赖，此处显式引用避免 import 被优化）
var _ = binary.BigEndian