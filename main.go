package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
)

const version = "1.0.0"

func main() {
	var (
		host    = flag.String("host", "127.0.0.1", "服务器地址")
		port    = flag.Int("port", 25565, "端口")
		account = flag.String("account", "", "账号（正版邮箱 / 网易手机号）")
		password = flag.String("password", "", "密码")
		world   = flag.String("world", "", "网易世界名（网易版必填）")
		file    = flag.String("file", "", "要导入的图纸文件路径")
		x       = flag.Int("x", 0, "导入 X 坐标")
		y       = flag.Int("y", 64, "导入 Y 坐标")
		z       = flag.Int("z", 0, "导入 Z 坐标")
		rotate  = flag.Int("rotate", 0, "旋转角度 0/90/180/270")
		mirror  = flag.String("mirror", "", "镜像 x / z / 空")
		rate    = flag.Int("rate", 20, "每秒区块数")
		skipAir = flag.Bool("skipAir", true, "跳过空气方块")
		dryRun  = flag.Bool("dry", false, "仅解析文件，不连接服务器")
		showVer = flag.Bool("v", false, "显示版本号")
	)
	flag.Parse()

	if *showVer {
		fmt.Println("MoreBuilder", version, runtime.Version())
		return
	}

	if *file == "" {
		fmt.Fprintln(os.Stderr, "用法: morebuilder -file <图纸文件> [选项]")
		flag.PrintDefaults()
		os.Exit(1)
	}

	// 解析阶段
	info, err := ParseFile(*file)
	if err != nil {
		log.Fatalf("解析失败: %v", err)
	}
	fmt.Printf("文件: %s\n格式: %s\n尺寸: %d×%d×%d\n方块数: %d\n作者: %s\n",
		fileName(*file), info.Format, info.SizeX, info.SizeY, info.SizeZ,
		len(info.Blocks), info.Author)

	if *dryRun {
		fmt.Println("（dry-run 模式，不连接服务器）")
		return
	}

	// 连接
	bot := NewBot(BotConfig{
		Host:     *host,
		Port:     *port,
		Account:  *account,
		Password: *password,
		World:    *world,
	})

	if err := bot.Connect(); err != nil {
		log.Fatalf("连接失败: %v", err)
	}
	defer bot.Disconnect()

	fmt.Printf("已连接: %s\n", bot.Username())

	// Ctrl+C 中止
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		fmt.Println("\n收到中断信号，正在停止...")
		bot.Abort()
	}()

	// 导入
	cfg := ImportConfig{
		TempPath: *file,
		Format:   info.Format,
		FileName: fileName(*file),
		Mode:     "survival",
		X:        *x,
		Y:        *y,
		Z:        *z,
		Rotate:   *rotate,
		Mirror:   *mirror,
		Rate:     *rate,
		SkipAir:  *skipAir,
	}

	if err := bot.Import(cfg); err != nil {
		log.Fatalf("导入失败: %v", err)
	}
}

func fileName(p string) string {
	parts := strings.Split(p, "/")
	return parts[len(parts)-1]
}