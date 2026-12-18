// Agent 探针端入口。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"probe/internal/agent"
)

// version 由构建时通过 -ldflags "-X main.version=..." 注入。
var version = "dev"

func main() {
	var cfg agent.Config
	flag.StringVar(&cfg.Server, "server", envOr("PROBE_SERVER", "ws://127.0.0.1:8008/api/agent"), "面板 WebSocket 地址")
	flag.StringVar(&cfg.Secret, "secret", "", "本机 secret（建议改用 -secret-file）")
	secretFile := flag.String("secret-file", os.Getenv("PROBE_SECRET_FILE"), "存放本机 secret 的文件")
	upgradeKey := flag.String("upgrade-key-file", os.Getenv("PROBE_UPGRADE_KEY_FILE"), "可信升级公钥文件（Ed25519，PKIX PEM）")
	flag.BoolVar(&cfg.DisableUpgrade, "disable-upgrade", false, "禁用面板下发的 Agent 自升级")
	flag.BoolVar(&cfg.AllowInsecureWS, "allow-insecure-ws", false, "允许非本机明文 WebSocket（仅可信网络）")
	flag.IntVar(&cfg.ReportPeriod, "period", 2, "指标上报间隔（秒）")
	flag.BoolVar(&cfg.DisableCommand, "disable-command", false, "禁用远程执行命令")
	showVersion := flag.Bool("version", false, "打印版本号并退出")
	flag.Parse()

	if *showVersion {
		fmt.Println(version)
		return
	}

	if err := agent.ValidateServerURL(cfg.Server, cfg.AllowInsecureWS); err != nil {
		log.Fatal(err)
	}
	if cfg.AllowInsecureWS && strings.HasPrefix(strings.ToLower(cfg.Server), "ws://") {
		log.Print("警告：使用明文 WebSocket，认证密钥和通信内容未加密")
	}
	if err := readCredentials(&cfg, *secretFile, *upgradeKey); err != nil {
		log.Fatal(err)
	}

	agent.Version = version
	agent.CleanupOldBinary()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log.Printf("probe agent %s starting", version)
	agent.NewClient(cfg).Run(ctx)
}

func readCredentials(cfg *agent.Config, secretFile, upgradeKey string) error {
	if secretFile != "" {
		if cfg.Secret != "" {
			return errors.New("不能同时指定 -secret 和 -secret-file")
		}
		f, err := os.Open(secretFile)
		if err != nil {
			return errors.New("无法打开 secret 文件")
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
			return errors.New("无法读取 secret 文件或文件无效")
		}
		if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			return errors.New("secret 文件仅允许所属用户访问，请设置为 0600 或 0400")
		}
		data, err := io.ReadAll(io.LimitReader(f, 4097))
		if err != nil || len(data) > 4096 {
			return errors.New("无法读取 secret 文件")
		}
		cfg.Secret = strings.TrimSpace(string(data))
	} else if cfg.Secret == "" {
		cfg.Secret = os.Getenv("PROBE_SECRET")
	}
	if cfg.Secret == "" {
		return errors.New("请使用 -secret-file 或 PROBE_SECRET_FILE 指定本机密钥文件")
	}
	if !cfg.DisableUpgrade && upgradeKey != "" {
		keyData, err := os.ReadFile(upgradeKey)
		if err != nil {
			return errors.New("无法读取升级公钥文件")
		}
		cfg.UpgradeKey, err = agent.ParseUpgradeKey(keyData)
		return err
	}
	return nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
