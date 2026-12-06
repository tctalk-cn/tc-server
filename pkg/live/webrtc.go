package live

import (
	"fmt"
	"net"

	"github.com/pion/interceptor"
	"github.com/pion/webrtc/v3"

	"github.com/liuhailove/tc-base-go/protocol/logger"
	"github.com/liuhailove/tc-server/pkg/config"
)

// NewWebRTCAPI 构建全局共享的 webrtc.API
// 同一个 API 可以被多个 PeerConnection 复用，UDP 端口/候选地址等都在这里统一配置
func NewWebRTCAPI(conf *config.Config) (*webrtc.API, error) {
	mediaEngine := &webrtc.MediaEngine{}
	if err := mediaEngine.RegisterDefaultCodecs(); err != nil {
		return nil, fmt.Errorf("注册默认编解码器失败: %w", err)
	}

	registry := &interceptor.Registry{}
	if err := webrtc.RegisterDefaultInterceptors(mediaEngine, registry); err != nil {
		return nil, fmt.Errorf("注册拦截器失败: %w", err)
	}

	settingEngine := webrtc.SettingEngine{}
	rtcConf := conf.RTC.RTCConfig

	switch {
	case rtcConf.UDPPort > 0:
		// 单端口模式：所有 WebRTC 流量复用同一个 UDP 端口，方便做端口映射
		udpConn, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4zero, Port: int(rtcConf.UDPPort)})
		if err != nil {
			return nil, fmt.Errorf("监听 UDP 端口 %d 失败: %w", rtcConf.UDPPort, err)
		}
		settingEngine.SetICEUDPMux(webrtc.NewICEUDPMux(nil, udpConn))
		logger.Infow("RTC 使用单 UDP 端口模式", "port", rtcConf.UDPPort)
	case rtcConf.ICEPortRangeStart > 0 && rtcConf.ICEPortRangeEnd > 0:
		if err := settingEngine.SetEphemeralUDPPortRange(uint16(rtcConf.ICEPortRangeStart), uint16(rtcConf.ICEPortRangeEnd)); err != nil {
			return nil, fmt.Errorf("设置 ICE 端口范围失败: %w", err)
		}
		logger.Infow("RTC 使用端口范围模式", "start", rtcConf.ICEPortRangeStart, "end", rtcConf.ICEPortRangeEnd)
	default:
		logger.Warnw("未配置 UDP 端口或端口范围，将使用系统随机端口", nil)
	}

	// 对外通告的 IP，云主机/容器里必须配置，否则客户端拿到的是内网地址
	if rtcConf.NodeIP != "" {
		settingEngine.SetNAT1To1IPs([]string{rtcConf.NodeIP}, webrtc.ICECandidateTypeHost)
		logger.Infow("RTC 对外通告 IP", "ip", rtcConf.NodeIP)
	}

	// 本机回环地址也能作为候选地址，方便本地联调
	settingEngine.SetIncludeLoopbackCandidate(true)

	// 允许 TCP 回退，弱网下至少能连上
	if rtcConf.TCPPort > 0 {
		conn, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4zero, Port: int(rtcConf.TCPPort)})
		if err != nil {
			logger.Warnw("监听 RTC TCP 端口失败，已禁用 TCP 回退", err, "port", rtcConf.TCPPort)
		} else {
			settingEngine.SetICETCPMux(webrtc.NewICETCPMux(nil, conn, 8))
			logger.Infow("RTC 已开启 TCP 回退", "port", rtcConf.TCPPort)
		}
	}

	return webrtc.NewAPI(
		webrtc.WithMediaEngine(mediaEngine),
		webrtc.WithInterceptorRegistry(registry),
		webrtc.WithSettingEngine(settingEngine),
	), nil
}

// iceServers 把配置里的 STUN 服务转换成 pion 需要的结构
func iceServers(conf *config.Config) []webrtc.ICEServer {
	urls := conf.RTC.RTCConfig.STUNServers
	if len(urls) == 0 {
		return nil
	}
	servers := make([]webrtc.ICEServer, 0, len(urls))
	for _, u := range urls {
		if u == "" {
			continue
		}
		servers = append(servers, webrtc.ICEServer{URLs: []string{u}})
	}
	return servers
}
