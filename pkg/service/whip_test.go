package service_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/rtp"
	"github.com/pion/webrtc/v3"

	"github.com/liuhailove/tc-server/pkg/config"
	"github.com/liuhailove/tc-server/pkg/live"
	"github.com/liuhailove/tc-server/pkg/service"
)

func newTestServer(t *testing.T, keys map[string]string) (*httptest.Server, *live.RoomManager) {
	t.Helper()

	conf := config.DefaultConfig
	conf.Development = true
	conf.RTC.RTCConfig.UDPPort = 0
	conf.RTC.RTCConfig.TCPPort = 0
	conf.RTC.RTCConfig.NodeIP = "127.0.0.1"
	conf.RTC.RTCConfig.STUNServers = nil

	manager, err := live.NewRoomManager(&conf)
	if err != nil {
		t.Fatalf("初始化 RoomManager 失败: %v", err)
	}
	manager.Start()

	srv := service.NewServer(manager, service.NewTokenVerifier(keys))
	ts := httptest.NewServer(srv.Handler())

	t.Cleanup(func() {
		ts.Close()
		manager.Stop()
	})
	return ts, manager
}

func postSDP(t *testing.T, url, sdp string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, "application/sdp", bytes.NewBufferString(sdp))
	if err != nil {
		t.Fatalf("请求 %s 失败: %v", url, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(body)
}

func waitFor(t *testing.T, desc string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", desc)
}

// TestWHIPPublishAndWHEPPlay 验证完整链路：WHIP 推流 -> 服务端转发 -> WHEP 播放端收到 RTP
func TestWHIPPublishAndWHEPPlay(t *testing.T) {
	ts, manager := newTestServer(t, nil)

	// ---------- 1. 推流端（模拟 ffmpeg / 浏览器） ----------
	pubPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("创建推流 PeerConnection 失败: %v", err)
	}
	defer pubPC.Close()

	localTrack, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000},
		"video", "host-stream",
	)
	if err != nil {
		t.Fatalf("创建本地轨道失败: %v", err)
	}
	if _, err := pubPC.AddTrack(localTrack); err != nil {
		t.Fatalf("添加轨道失败: %v", err)
	}

	offer, err := pubPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("创建 offer 失败: %v", err)
	}
	gatherComplete := webrtc.GatheringCompletePromise(pubPC)
	if err := pubPC.SetLocalDescription(offer); err != nil {
		t.Fatalf("设置本地描述失败: %v", err)
	}
	<-gatherComplete

	resp, answerSDP := postSDP(t, ts.URL+"/whip/publish?room=live1&identity=host", pubPC.LocalDescription().SDP)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("推流握手失败, status=%d body=%s", resp.StatusCode, answerSDP)
	}
	if c := strings.Count(answerSDP, "a=candidate"); c == 0 {
		t.Fatalf("answer 没有任何 ICE 候选: %s", answerSDP)
	} else {
		t.Logf("answer 候选数=%d", c)
	}
	if !strings.Contains(answerSDP, "v=0") {
		t.Fatalf("answer 不合法: %s", answerSDP)
	}
	if loc := resp.Header.Get("Location"); loc == "" {
		t.Fatalf("缺少 Location 响应头")
	}

	if err := pubPC.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  answerSDP,
	}); err != nil {
		t.Fatalf("设置远端描述失败: %v", err)
	}

	act := ""
	for _, line := range strings.Split(answerSDP, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "m=") || strings.Contains(line, "only") || strings.Contains(line, "inactive") {
			act += line + " | "
		}
	}
	t.Logf("answer 方向: %s", act)

	// pion 要收到第一个 RTP 包才会触发 OnTrack，所以先开始推送
	stopPush := make(chan struct{})
	go pushRTP(localTrack, stopPush)
	defer close(stopPush)

	// 服务端要能感知到推流轨道
	waitFor(t, "服务端登记推流轨道", 10*time.Second, func() bool {
		room := manager.GetRoom("live1")
		return room != nil && len(room.PublishedTracks()) > 0
	})

	// ---------- 2. 播放端 ----------
	subPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("创建播放 PeerConnection 失败: %v", err)
	}
	defer subPC.Close()

	if _, err := subPC.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{
		Direction: webrtc.RTPTransceiverDirectionRecvonly,
	}); err != nil {
		t.Fatalf("添加 recvonly transceiver 失败: %v", err)
	}

	var received int64
	subPC.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			if _, _, err := remote.ReadRTP(); err != nil {
				return
			}
			atomic.AddInt64(&received, 1)
		}
	})

	playOffer, err := subPC.CreateOffer(nil)
	if err != nil {
		t.Fatalf("创建播放 offer 失败: %v", err)
	}
	playGather := webrtc.GatheringCompletePromise(subPC)
	if err := subPC.SetLocalDescription(playOffer); err != nil {
		t.Fatalf("设置播放端本地描述失败: %v", err)
	}
	<-playGather

	playResp, playAnswer := postSDP(t, ts.URL+"/whep/play?room=live1&identity=viewer", subPC.LocalDescription().SDP)
	if playResp.StatusCode != http.StatusCreated {
		t.Fatalf("播放握手失败, status=%d body=%s", playResp.StatusCode, playAnswer)
	}
	if err := subPC.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  playAnswer,
	}); err != nil {
		t.Fatalf("设置播放端远端描述失败: %v", err)
	}

	// ---------- 3. 等待播放端收到转发的 RTP ----------
	waitFor(t, "播放端收到转发的 RTP 包", 15*time.Second, func() bool {
		return atomic.LoadInt64(&received) > 10
	})

	t.Logf("播放端共收到 %d 个 RTP 包", atomic.LoadInt64(&received))

	// ---------- 4. 停止会话 ----------
	location := playResp.Header.Get("Location")
	if location != "" {
		path := location
		if idx := strings.Index(location, "/whep/"); idx >= 0 {
			path = location[idx:]
		}
		req, _ := http.NewRequest(http.MethodDelete, ts.URL+path, nil)
		delResp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("停止会话失败: %v", err)
		}
		delResp.Body.Close()
		if delResp.StatusCode != http.StatusOK {
			t.Fatalf("停止会话返回 %d", delResp.StatusCode)
		}
	}
}

// pushRTP 模拟推流端持续发送视频帧
func pushRTP(track *webrtc.TrackLocalStaticRTP, stop <-chan struct{}) {
	seq := uint16(0)
	ts := uint32(0)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			_ = track.WriteRTP(&rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    96,
					SequenceNumber: seq,
					Timestamp:      ts,
					SSRC:           1234,
				},
				Payload: []byte{0x10, 0x00, 0x00},
			})
			seq++
			ts += 3000
		}
	}
}

// TestTokenAuth 验证开启鉴权后无 token 被拒绝、带正确 token 可推流
func TestTokenAuth(t *testing.T) {
	keys := map[string]string{"devkey": "devsecret"}
	ts, _ := newTestServer(t, keys)

	offer := buildOffer(t)

	// 没有 token
	resp, body := postSDP(t, ts.URL+"/whip/publish?room=secure&identity=host", offer)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无 token 应该返回 401，实际 %d body=%s", resp.StatusCode, body)
	}

	// 用 REST 接口签发 token
	payload := `{"room":"secure","identity":"host","ttlSeconds":60}`
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/live/tokens", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", "devkey")
	tokenResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("签发 token 失败: %v", err)
	}
	tokenBody, _ := io.ReadAll(tokenResp.Body)
	tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusOK {
		t.Fatalf("签发 token 返回 %d: %s", tokenResp.StatusCode, tokenBody)
	}

	var data struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(tokenBody, &data); err != nil {
		t.Fatalf("解析 token 响应失败: %v", err)
	}
	if data.Token == "" {
		t.Fatalf("token 为空")
	}

	resp2, body2 := postSDP(t, ts.URL+"/whip/publish?room=secure&identity=host&token="+data.Token, offer)
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("带正确 token 应该成功，实际 %d body=%s", resp2.StatusCode, body2)
	}
	resp2.Body.Close()
}

// buildOffer 造一个只带一条视频轨的 offer
func buildOffer(t *testing.T) string {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("创建 PeerConnection 失败: %v", err)
	}
	defer pc.Close()

	track, err := webrtc.NewTrackLocalStaticRTP(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeVP8, ClockRate: 90000}, "v", "s")
	if err != nil {
		t.Fatalf("创建轨道失败: %v", err)
	}
	if _, err := pc.AddTrack(track); err != nil {
		t.Fatalf("添加轨道失败: %v", err)
	}

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatalf("创建 offer 失败: %v", err)
	}
	gather := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatalf("设置本地描述失败: %v", err)
	}
	<-gather
	return pc.LocalDescription().SDP
}
