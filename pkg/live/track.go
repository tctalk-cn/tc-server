package live

import (
	"sync"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v3"

	"github.com/liuhailove/tc-base-go/protocol/logger"
)

// TrackStats 单路轨道的转发统计，给 REST 接口和前端展示用
type TrackStats struct {
	SID          string    `json:"sid"`
	Kind         string    `json:"kind"`
	MimeType     string    `json:"mimeType"`
	StreamID     string    `json:"streamId"`
	Publisher    string    `json:"publisher"`
	Subscribers  int       `json:"subscribers"`
	Packets      uint64    `json:"packets"`
	Bytes        uint64    `json:"bytes"`
	LastPacketAt time.Time `json:"lastPacketAt"`
}

// PublishedTrack 一路已发布的媒体轨道
// 它负责从发布者的 TrackRemote 读 RTP，再同步写给所有订阅者
type PublishedTrack struct {
	mu          sync.RWMutex
	sid         string
	streamID    string
	publisher   *Participant
	remote      *webrtc.TrackRemote
	codec       webrtc.RTPCodecCapability
	kind        webrtc.RTPCodecType
	subscribers map[string]*webrtc.TrackLocalStaticRTP
	closed      bool

	packets      uint64
	bytes        uint64
	lastPacketAt time.Time
}

func newPublishedTrack(sid string, publisher *Participant, remote *webrtc.TrackRemote) *PublishedTrack {
	codec := remote.Codec()
	return &PublishedTrack{
		sid:         sid,
		streamID:    publisher.Identity(),
		publisher:   publisher,
		remote:      remote,
		codec:       codec.RTPCodecCapability,
		kind:        remote.Kind(),
		subscribers: make(map[string]*webrtc.TrackLocalStaticRTP),
	}
}

// SID 轨道ID
func (t *PublishedTrack) SID() string { return t.sid }

// StreamID 流ID（这里用发布者身份，方便前端按流分组）
func (t *PublishedTrack) StreamID() string { return t.streamID }

// Publisher 发布者
func (t *PublishedTrack) Publisher() *Participant { return t.publisher }

// Codec 编解码参数
func (t *PublishedTrack) Codec() webrtc.RTPCodecCapability { return t.codec }

// Kind 轨道类型（音频/视频）
func (t *PublishedTrack) Kind() string {
	if t.kind == webrtc.RTPCodecTypeAudio {
		return "audio"
	}
	return "video"
}

func (t *PublishedTrack) isClosed() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.closed
}

// AddSubscriber 新增订阅者，key 一般是订阅者的 participant sid
func (t *PublishedTrack) AddSubscriber(key string, local *webrtc.TrackLocalStaticRTP) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.subscribers[key] = local
	t.mu.Unlock()

	// 新订阅者肯定需要关键帧，主动向发布者要一次 PLI
	t.RequestKeyFrame()
}

// RemoveSubscriber 移除订阅者
func (t *PublishedTrack) RemoveSubscriber(key string) {
	t.mu.Lock()
	delete(t.subscribers, key)
	t.mu.Unlock()
}

// RequestKeyFrame 向发布者请求关键帧
func (t *PublishedTrack) RequestKeyFrame() {
	if t.Kind() != "video" {
		return
	}
	pc := t.publisher.PeerConnection()
	if pc == nil {
		return
	}
	if err := pc.WriteRTCP([]rtcp.Packet{
		&rtcp.PictureLossIndication{MediaSSRC: uint32(t.remote.SSRC())},
	}); err != nil {
		logger.Debugw("请求关键帧失败", "track", t.sid, "error", err.Error())
	}
}

// Start 启动转发循环
func (t *PublishedTrack) Start() {
	go func() {
		buf := make([]byte, 1500)
		packet := &rtp.Packet{}
		for {
			n, _, err := t.remote.Read(buf)
			if err != nil {
				if !t.isClosed() {
					logger.Infow("发布轨道结束", "track", t.sid, "publisher", t.publisher.Identity())
				}
				return
			}
			if err := packet.Unmarshal(buf[:n]); err != nil {
				continue
			}

			t.mu.Lock()
			t.packets++
			t.bytes += uint64(n)
			t.lastPacketAt = time.Now()
			locals := make([]*webrtc.TrackLocalStaticRTP, 0, len(t.subscribers))
			for _, local := range t.subscribers {
				locals = append(locals, local)
			}
			t.mu.Unlock()

			for _, local := range locals {
				// WriteRTP 会按各自的协商结果改写 SSRC 与 payload type
				_ = local.WriteRTP(packet)
			}
		}
	}()
}

// Stats 统计快照
func (t *PublishedTrack) Stats() TrackStats {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return TrackStats{
		SID:          t.sid,
		Kind:         t.Kind(),
		MimeType:     t.codec.MimeType,
		StreamID:     t.streamID,
		Publisher:    t.publisher.Identity(),
		Subscribers:  len(t.subscribers),
		Packets:      t.packets,
		Bytes:        t.bytes,
		LastPacketAt: t.lastPacketAt,
	}
}

// Close 关闭轨道
func (t *PublishedTrack) Close() {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	t.closed = true
	t.subscribers = make(map[string]*webrtc.TrackLocalStaticRTP)
	t.mu.Unlock()
}
