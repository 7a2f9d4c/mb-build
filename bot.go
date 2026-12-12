package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/sandertv/gophertunnel/minecraft"
	"github.com/sandertv/gophertunnel/minecraft/protocol"
	"github.com/sandertv/gophertunnel/minecraft/protocol/packet"
)

type BotConfig struct {
	Mode       string
	RoomCode   string
	Cookie     string
	AuthServer string
	IP         string
	Port       int
	BotName    string
	Password   string
}

type Bot struct {
	cfg   BotConfig
	conn  *minecraft.Conn
	enc   *packet.Encoder
	dec   *packet.Decoder
	mu    sync.Mutex
	alive atomic.Bool
	abort atomic.Bool

	prog   Progress
	progMu sync.Mutex
}

func NewBot(cfg BotConfig) *Bot {
	return &Bot{cfg: cfg}
}

/* ---------------- 连接 ---------------- */

func (b *Bot) Connect() error {
	switch b.cfg.Mode {
	case "lobby":
		return b.connectLobby()
	case "local":
		return b.connectLocal()
	default:
		return errors.New("未知的房间类型")
	}
}

// connectLobby 联机大厅：校验 Cookie → 进入 19 位房间号
func (b *Bot) connectLobby() error {
	if len(b.cfg.RoomCode) != 19 {
		return errors.New("房间号必须为19位")
	}
	if err := b.verifyCookie(); err != nil {
		return err
	}

	addr := fmt.Sprintf("%s:%d", lobbyHost(b.cfg.RoomCode), 19132)
	d := minecraft.Dialer{
		Name:       b.cfg.BotName,
		AuthMethod: minecraft.AuthMethodOffline,
	}
	conn, err := d.Dial("raknet", addr)
	if err != nil {
		return fmt.Errorf("进入房间失败: %w", err)
	}
	b.bind(conn)

	// 进入房间后发送密码
	if b.cfg.Password != "" {
		_ = b.Command("room password " + b.cfg.Password)
		time.Sleep(300 * time.Millisecond)
	}
	// 进入成功提示
	_ = b.Say("MoreBuilder导入器机器人已进入")
	return nil
}

func (b *Bot) connectLocal() error {
	addr := fmt.Sprintf("%s:%d", b.cfg.IP, b.cfg.Port)
	d := minecraft.Dialer{
		Name:       b.cfg.BotName,
		AuthMethod: minecraft.AuthMethodOffline,
	}
	conn, err := d.Dial("raknet", addr)
	if err != nil {
		return fmt.Errorf("连接失败: %w", err)
	}
	b.bind(conn)

	if b.cfg.Password != "" {
		_ = b.Command("room password " + b.cfg.Password)
		time.Sleep(300 * time.Millisecond)
	}
	_ = b.Say("MoreBuilder导入器机器人已进入")
	return nil
}

func (b *Bot) bind(conn *minecraft.Conn) {
	b.conn = conn
	b.enc = packet.NewEncoder(conn)
	b.dec = packet.NewDecoder(conn)
	b.alive.Store(true)
	go b.readLoop()
}

// verifyCookie 校验网易 Cookie 凭证
func (b *Bot) verifyCookie() error {
	if b.cfg.Cookie == "" {
		return errors.New("Cookie 不能为空")
	}
	if b.cfg.AuthServer == "" {
		return nil // 未配置鉴权服务器则跳过
	}
	req, err := http.NewRequest(http.MethodGet,
		strings.TrimRight(b.cfg.AuthServer, "/")+"/api/user/me", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Cookie", b.cfg.Cookie)

	c := &http.Client{Timeout: 10 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("凭证校验失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Cookie 无效或已过期 (HTTP %d)", resp.StatusCode)
	}
	return nil
}

func lobbyHost(code string) string {
	// 网易联机大厅统一入口，房间号通过握手包传递
	return "mc-lobby.nie.netease.com"
}

/* ---------------- 收发 ---------------- */

func (b *Bot) readLoop() {
	defer b.alive.Store(false)
	for b.alive.Load() {
		pk, err := b.dec.Decode()
		if err != nil {
			return
		}
		switch v := pk.(type) {
		case *packet.Text:
			// 记录聊天，可用于后续解析 TPS 等
			_ = v
		case *packet.SetTitle:
			// 标题类消息，进度条 actionbar 回执
			_ = v
		}
	}
}

func (b *Bot) Command(cmd string) error {
	if !b.Connected() {
		return errors.New("未连接")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enc.Encode(&packet.CommandRequest{
		Command:   cmd,
		Overridden: false,
	})
}

func (b *Bot) Say(text string) error {
	if !b.Connected() {
		return errors.New("未连接")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enc.Encode(&packet.Text{
		TextType: protocol.TextTypeChat,
		SourceName: b.cfg.BotName,
		Message: text,
	})
}

// ActionBar 发送 titleraw actionbar 实时进度
func (b *Bot) ActionBar(jsonPayload string) error {
	return b.Command("titleraw @a actionbar " + jsonPayload)
}

func (b *Bot) Teleport(x, y, z int) error {
	return b.Command(fmt.Sprintf("tp @s %d %d %d", x, y, z))
}

func (b *Bot) Position() (int, int, int) {
	if b.conn == nil {
		return 0, 0, 0
	}
	f := b.conn.PacketFilter
	_ = f
	return 0, 0,0, 0, 0
}

func (b *Bot) Connected() bool {
	return b.alive.Load() && b.conn != nil
}

func (b *Bot) Disconnect() {
	if !b.alive.Load() {
		return
	}
	b.alive.Store(false)
	b.abort.Store(true)
	if b.conn != nil {
		_ = b.conn.Close()
	}
}

/* ---------------- 进度 ---------------- */

type Progress struct {
	Total      int     `json:"total"`
	Done       int     `json:"done"`
	Percent    int     `json:"percent"`
	ChunkRatio float64 `json:"chunkRatio"`
	TPS        float64 `json:"tps"`
	Speed      string  `json:"speed"`
	Blocks     int64   `json:"blocks"`
	LastMsg    string  `json:"lastMsg"`
	Finished   bool    `json:"finished"`
}

func (b *Bot) Progress() Progress {
	b.progMu.Lock()
	defer b.progMu.Unlock()
	return b.prog
}

func (b *Bot) setProgress(fn func(p *Progress)) {
	b.progMu.Lock()
	fn(&b.prog)
	p := b.prog
	b.progMu.Unlock()

	// 推送到 actionbar
	payload := fmt.Sprintf(
		`{"rawtext":[{"text":"§b[MoreBuilder] §f%d%% §7(%d/%d) §a%s"}]}`,
		p.Percent, p.Done, p.Total, p.Speed,
	)
	_ = b.ActionBar(payload)
}

func (b *Bot) Abort() {
	b.abort.Store(true)
}

/* ---------------- 导入主流程 ---------------- */

type ImportConfig struct {
	TempPath string `json:"tempPath"`
	Format   string `json:"format"`
	FileName string `json:"fileName"`
	Mode     string `json:"mode"` // survival / creative
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Z        int    `json:"z"`
	Rotate   int    `json:"rotate"`
	Mirror   string `json:"mirror"`
	Rate     int    `json:"rate"`
	SkipAir  bool   `json:"skipAir"`
}

// Import 分块导入：按 16×16 区块切分，逐块放置
func (b *Bot) Import(cfg ImportConfig) error {
	if !b.Connected() {
		return errors.New("未连接")
	}
	b.abort.Store(false)

	info, err := ParseFile(cfg.TempPath)
	if err != nil {
		return err
	}

	// 坐标变换
	blocks := Transform(info.Blocks, cfg.Rotate, cfg.Mirror)
	sizeX, sizeY, sizeZ := info.SizeX, info.SizeY, info.SizeZ

	// 按区块分组
	chunks := make(map[ChunkPos][]Block)
	for _, bl := range blocks {
		if cfg.SkipAir && bl.State == "minecraft:air" {
			continue
		}
		cp := ChunkPos{
			X: (bl.X + cfg.X) >> 4,
			Z: (bl.Z + cfg.Z) >> 4,
		}
		chunks[cp] = append(chunks[cp], bl)
	}

	total := len(chunks)
	b.setProgress(func(p *Progress) {
		p.Total = total
		p.Done = 0
		p.Percent = 0
		p.Finished = false
		p.Blocks = 0
		p.LastMsg = fmt.Sprintf("开始导入 %s (%d×%d×%d)", cfg.FileName, sizeX, sizeY, sizeZ)
	})

	start := time.Now()
	done := 0
	var totalBlocks int64

	for cp, list := range chunks {
		if b.abort.Load() {
			b.setProgress(func(p *Progress) {
				p.LastMsg = "导入已中止"
			})
			return errors.New("已中止")
		}

		// 移动到区块附近
		cx, cz := cp.X<<4, cp.Z<<4
		_ = b.Teleport(cx+cfg.X, cfg.Y, cz+cfg.Z)
		time.Sleep(20 * time.Millisecond)

		// 批量放置
		if err := b.placeBatch(list, cfg, cp); err != nil {
			b.setProgress(func(p *Progress) {
				p.LastMsg = "区块导入失败: " + err.Error()
			})
			return err
		}

		done++
		totalBlocks += int64(len(list))
		elapsed := time.Since(start).Seconds()

		b.setProgress(func(p *Progress) {
			p.Done = done
			p.Percent = done * 100 / total
			p.ChunkRatio = float64(done) / float64(total)
			p.Blocks = totalBlocks
			p.TPS = float64(totalBlocks) / elapsed
			p.Speed = fmt.Sprintf("%.1f 方块/秒", float64(len(list))/0.2)
			p.LastMsg = fmt.Sprintf("区块 %d,%d 完成 (%d/%d)", cp.X, cp.Z, done, total)
		})

		// 限速
		time.Sleep(time.Duration(1000/cfg.Rate) * time.Millisecond)
	}

	b.setProgress(func(p *Progress) {
		p.Finished = true
		p.Percent = 100
		p.LastMsg = fmt.Sprintf("导入完成，共 %d 个方块，耗时 %.1fs", totalBlocks, time.Since(start).Seconds())
	})
	_ = b.Say("MoreBuilder 导入完成")
	return nil
}

// placeBatch 在单个区块内批量放置方块
func (b *Bot) placeBatch(list []Block, cfg ImportConfig, cp ChunkPos) error {
	// 生存模式：模拟放置（需要手持对应方块）
	// 创造/管理员：使用 setblock 指令批量执行
	var sb strings.Builder
	sb.WriteString("execute @a ~ ~ ~ ")

	for i, bl := range list {
		x, y, z := bl.X+cfg.X, bl.Y+cfg.Y, bl.Z+cfg.Z
		cmd := fmt.Sprintf("setblock %d %d %d %s", x, y, z, bl.State)
		if bl.Data != "" {
			cmd += " " + bl.Data
		}
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(cmd)
	}

	// 分批提交，避免指令过长
	const batch = 64
	cmds := strings.Split(sb.String(), "\n")
	for i := 0; i < len(cmds); i += batch {
		if b.abort.Load() {
			return errors.New("已中止")
		}
		end := i + batch
		if end > len(cmds) {
			end = len(cmds)
		}
		if err := b.Command(strings.Join(cmds[i:end], "\n")); err != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil
}