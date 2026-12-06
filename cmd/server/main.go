package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/urfave/cli/v2"
	"gopkg.in/yaml.v3"

	"github.com/liuhailove/tc-base-go/protocol/logger"
	"github.com/liuhailove/tc-server/pkg/config"
	"github.com/liuhailove/tc-server/pkg/live"
	"github.com/liuhailove/tc-server/pkg/service"
)

var baseFlags = []cli.Flag{
	&cli.StringFlag{Name: "config", Usage: "TCLive 配置文件路径(yaml)"},
	&cli.StringFlag{Name: "bind", Usage: "监听地址，默认 :7880，与 port 冲突时优先使用 bind", EnvVars: []string{"TCLIVE_BIND"}},
	&cli.IntFlag{Name: "port", Usage: "HTTP 端口", EnvVars: []string{"TCLIVE_PORT"}},
	&cli.StringFlag{Name: "keys", Usage: "api key/secret，格式 key: secret，多个用逗号分隔", EnvVars: []string{"TCLIVE_KEYS"}},
	&cli.StringFlag{Name: "node-ip", Usage: "对外通告的 IP（云主机必填）", EnvVars: []string{"NODE_IP"}},
	&cli.IntFlag{Name: "udp-port", Usage: "WebRTC 单 UDP 端口，0 表示使用随机端口范围", EnvVars: []string{"UDP_PORT"}},
	&cli.IntFlag{Name: "tcp-port", Usage: "WebRTC TCP 回退端口，0 表示关闭", EnvVars: []string{"TCP_PORT"}},
	&cli.StringFlag{Name: "region", Usage: "节点所在地区", EnvVars: []string{"TCLIVE_REGION"}},
	&cli.BoolFlag{Name: "dev", Usage: "开发模式：debug 日志 + 单 UDP 端口"},
}

func main() {
	app := &cli.App{
		Name:   "tc-server",
		Usage:  "TC Live 直播服务：WHIP 推流 / WHEP 播放",
		Flags:  baseFlags,
		Action: run,
	}
	if err := app.Run(os.Args); err != nil {
		fmt.Fprintf(os.Stderr, "启动失败: %v\n", err)
		os.Exit(1)
	}
}

func run(c *cli.Context) error {
	conf, err := loadConfig(c)
	if err != nil {
		return err
	}

	config.InitLoggerFromConfig(&conf.Logging)

	manager, err := live.NewRoomManager(conf)
	if err != nil {
		return fmt.Errorf("初始化 RTC 失败: %w", err)
	}
	manager.Start()
	defer manager.Stop()

	verifier := service.NewTokenVerifier(conf.Keys)
	srv := service.NewServer(manager, verifier)

	handler := srv.Handler()
	addrs := listenAddresses(c, conf)

	servers := make([]*http.Server, 0, len(addrs))
	for _, addr := range addrs {
		servers = append(servers, &http.Server{
			Addr:              addr,
			Handler:           handler,
			ReadHeaderTimeout: 10 * time.Second,
		})
	}

	errCh := make(chan error, len(servers))
	for _, s := range servers {
		go func(s *http.Server) {
			logger.Infow("HTTP 服务已启动", "addr", s.Addr)
			if err := s.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				errCh <- err
			}
		}(s)
	}

	printStartup(conf, addrs, verifier.Enabled())

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	select {
	case <-stop:
		logger.Infow("收到退出信号，开始优雅关闭")
	case err := <-errCh:
		logger.Errorw("HTTP 服务异常退出", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(ctx)
	}
	return nil
}

func loadConfig(c *cli.Context) (*config.Config, error) {
	conf := config.DefaultConfig

	if path := c.String("config"); path != "" {
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("读取配置文件失败: %w", err)
		}
		if err := yaml.Unmarshal(raw, &conf); err != nil {
			return nil, fmt.Errorf("解析配置文件失败: %w", err)
		}
	}

	if c.IsSet("port") {
		conf.Port = uint32(c.Int("port"))
	}
	if c.IsSet("bind") {
		conf.BindAddresses = []string{c.String("bind")}
	}
	if c.IsSet("node-ip") {
		conf.RTC.RTCConfig.NodeIP = c.String("node-ip")
	}
	if c.IsSet("udp-port") {
		conf.RTC.RTCConfig.UDPPort = uint32(c.Int("udp-port"))
	}
	if c.IsSet("tcp-port") {
		conf.RTC.RTCConfig.TCPPort = uint32(c.Int("tcp-port"))
	}
	if c.IsSet("region") {
		conf.Region = c.String("region")
	}
	if c.Bool("dev") {
		conf.Development = true
	}
	if c.IsSet("keys") {
		keys, err := parseKeys(c.String("keys"))
		if err != nil {
			return nil, err
		}
		conf.Keys = keys
	}

	// 开发模式默认走单 UDP 端口，方便本地/容器联调
	if conf.Development && conf.RTC.RTCConfig.UDPPort == 0 {
		conf.RTC.RTCConfig.UDPPort = 7882
	}

	// 兜底：没配端口就用 7880
	if len(conf.BindAddresses) == 0 && conf.Port == 0 {
		conf.Port = 7880
	}
	return &conf, nil
}

func parseKeys(raw string) (map[string]string, error) {
	keys := make(map[string]string)
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		parts := strings.SplitN(item, ":", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
			return nil, fmt.Errorf("keys 格式错误，应为 key: secret: %s", item)
		}
		keys[strings.TrimSpace(parts[0])] = strings.TrimSpace(parts[1])
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("keys 不能为空")
	}
	return keys, nil
}

func listenAddresses(c *cli.Context, conf *config.Config) []string {
	if len(conf.BindAddresses) > 0 {
		return conf.BindAddresses
	}
	return []string{fmt.Sprintf(":%d", conf.Port)}
}

func printStartup(conf *config.Config, addrs []string, authEnabled bool) {
	for _, addr := range addrs {
		host := addr
		if strings.HasPrefix(addr, ":") {
			host = "127.0.0.1" + addr
		}
		fmt.Printf(`
====================================================
 TC Live 已启动
 页面/接口   http://%s/
 推流(WHIP)  http://%s/whip/publish?room=demo&identity=host
 播放(WHEP)  http://%s/whep/play?room=demo&identity=viewer
 房间接口    http://%s/api/v1/live/rooms
 鉴权        %s
 UDP 端口    %d
====================================================
`, host, host, host, host, map[bool]string{true: "已开启(需 token)", false: "未开启(开发模式)"}[authEnabled], conf.RTC.RTCConfig.UDPPort)
	}
}
