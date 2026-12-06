package live

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v3"

	"github.com/liuhailove/tc-base-go/protocol/logger"
)

// ParticipantKind 参与者类型
type ParticipantKind int

const (
	// KindPublisher 推流端，只发布不订阅，对应 WHIP
	KindPublisher ParticipantKind = iota
	// KindSubscriber 播放端，只订阅不发布，对应 WHEP
	KindSubscriber
)

func (k ParticipantKind) String() string {
	if k == KindSubscriber {
		return "subscriber"
	}
	return "publisher"
}

var (
	// ErrParticipantClosed 参与者已关闭
	ErrParticipantClosed = errors.New("参与者已关闭")
	// ErrNoOffer 没有提供 SDP offer
	ErrNoOffer = errors.New("缺少 SDP offer")
)

// Participant 一个 WebRTC 连接，推流端或播放端
type Participant struct {
	mu         sync.RWMutex
	sid        string
	identity   string
	name       string
	kind       ParticipantKind
	room       *Room
	pc         *webrtc.PeerConnection
	published  map[string]*PublishedTrack
	subscribed map[string]*webrtc.TrackLocalStaticRTP
	createdAt  time.Time
	metadata   string
	remoteAddr string

	closeOnce sync.Once
	closed    chan struct{}
}

func newParticipant(room *Room, identity, name string, kind ParticipantKind, api *webrtc.API, runtime *runtimeConfig) (*Participant, error) {
	pc, err := api.NewPeerConnection(webrtc.Configuration{ICEServers: runtime.iceServers})
	if err != nil {
		return nil, err
	}

	p := &Participant{
		sid:        newID("PA"),
		identity:   identity,
		name:       name,
		kind:       kind,
		room:       room,
		pc:         pc,
		published:  make(map[string]*PublishedTrack),
		subscribed: make(map[string]*webrtc.TrackLocalStaticRTP),
		createdAt:  time.Now(),
		closed:     make(chan struct{}),
	}

	pc.OnTrack(p.onRemoteTrack)
	pc.OnICEConnectionStateChange(func(state webrtc.ICEConnectionState) {
		logger.Debugw("ICE 状态变化", "identity", p.identity, "state", state.String())
		switch state {
		case webrtc.ICEConnectionStateFailed, webrtc.ICEConnectionStateClosed:
			p.Close()
		}
	})

	return p, nil
}

// SID 参与者ID
func (p *Participant) SID() string { return p.sid }

// Identity 参与者标识
func (p *Participant) Identity() string { return p.identity }

// Name 参与者名称
func (p *Participant) Name() string { return p.name }

// Kind 参与者类型
func (p *Participant) Kind() ParticipantKind { return p.kind }

// PeerConnection 底层连接
func (p *Participant) PeerConnection() *webrtc.PeerConnection { return p.pc }

// CreatedAt 加入时间
func (p *Participant) CreatedAt() time.Time { return p.createdAt }

// Metadata 元数据
func (p *Participant) Metadata() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.metadata
}

// SetMetadata 设置元数据
func (p *Participant) SetMetadata(md string) {
	p.mu.Lock()
	p.metadata = md
	p.mu.Unlock()
}

// SetName 设置名称
func (p *Participant) SetName(name string) {
	p.mu.Lock()
	p.name = name
	p.mu.Unlock()
}

// PublishedTracks 已发布的轨道
func (p *Participant) PublishedTracks() []*PublishedTrack {
	p.mu.RLock()
	defer p.mu.RUnlock()
	tracks := make([]*PublishedTrack, 0, len(p.published))
	for _, t := range p.published {
		tracks = append(tracks, t)
	}
	return tracks
}

// HandleOffer 处理 SDP offer 并返回 answer
// media 发布者：answer 中只有 recvonly 的 m 行，真正的推流轨道在 OnTrack 回调里收
// media 订阅者：先把房间中已存在的轨道加进来，再生成 answer
func (p *Participant) HandleOffer(offer webrtc.SessionDescription) (*webrtc.SessionDescription, error) {
	select {
	case <-p.closed:
		return nil, ErrParticipantClosed
	default:
	}

	// pion 的 SDP 解析依赖行尾换行，去掉末尾换行会直接报 io.EOF
	offer.SDP = normalizeSDP(offer.SDP)

	if p.kind == KindSubscriber {
		// 先把房间已有的轨道挂上，pion 会用这些 transceiver 去匹配 offer 里的 m 行
		for _, track := range p.room.PublishedTracks() {
			if err := p.Subscribe(track); err != nil {
				logger.Warnw("订阅轨道失败", err, "identity", p.identity, "track", track.SID())
			}
		}
	}

	if err := p.pc.SetRemoteDescription(offer); err != nil {
		return nil, fmt.Errorf("设置远端 SDP 失败: %w", err)
	}

	answer, err := p.pc.CreateAnswer(nil)
	if err != nil {
		return nil, fmt.Errorf("创建 answer 失败: %w", err)
	}

	gatherComplete := webrtc.GatheringCompletePromise(p.pc)
	if err := p.pc.SetLocalDescription(answer); err != nil {
		return nil, fmt.Errorf("设置本地 SDP 失败: %w", err)
	}

	// 等 ICE 收集完成，回一个完整 SDP，客户端就不用再走 trickle
	select {
	case <-gatherComplete:
	case <-time.After(3 * time.Second):
		logger.Warnw("ICE 收集超时，返回当前已收集的候选地址", nil, "identity", p.identity)
	}

	local := p.pc.LocalDescription()
	if local == nil {
		return nil, errors.New("生成 answer 失败")
	}
	return local, nil
}

// normalizeSDP SDP 必须以保证换行结尾，否则 pion 解析会返回 io.EOF
func normalizeSDP(sdp string) string {
	sdp = strings.TrimSpace(sdp)
	if !strings.HasSuffix(sdp, "\n") {
		sdp += "\r\n"
	}
	return sdp
}

// AddICECandidate 处理 trickle ICE（PATCH 请求）
func (p *Participant) AddICECandidate(candidate webrtc.ICECandidateInit) error {
	return p.pc.AddICECandidate(candidate)
}

// Subscribe 订阅一路轨道
func (p *Participant) Subscribe(track *PublishedTrack) error {
	p.mu.Lock()
	if _, ok := p.subscribed[track.SID()]; ok {
		p.mu.Unlock()
		return nil
	}
	p.mu.Unlock()

	local, err := webrtc.NewTrackLocalStaticRTP(track.Codec(), track.SID(), track.StreamID())
	if err != nil {
		return err
	}
	sender, err := p.pc.AddTrack(local)
	if err != nil {
		return err
	}

	// RTCP 必须读走，否则发送端缓冲会阻塞
	go func() {
		buf := make([]byte, 1500)
		for {
			if _, _, err := sender.Read(buf); err != nil {
				return
			}
		}
	}()

	p.mu.Lock()
	p.subscribed[track.SID()] = local
	p.mu.Unlock()

	track.AddSubscriber(p.sid, local)
	return nil
}

// onRemoteTrack 发布者推上来的轨道
func (p *Participant) onRemoteTrack(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
	if p.kind != KindPublisher {
		logger.Warnw("非推流端收到了轨道，已忽略", nil, "identity", p.identity)
		return
	}

	track := newPublishedTrack(newID("TR"), p, remote)
	p.mu.Lock()
	p.published[track.SID()] = track
	p.mu.Unlock()

	logger.Infow("收到推流轨道",
		"room", p.room.Name(),
		"identity", p.identity,
		"track", track.SID(),
		"kind", track.Kind(),
		"codec", track.Codec().MimeType,
		"ssrc", remote.SSRC(),
	)

	track.Start()
	p.room.onTrackPublished(track)
}

// UnpublishAll 撤销本参与者的所有轨道
func (p *Participant) UnpublishAll() {
	p.mu.Lock()
	tracks := make([]*PublishedTrack, 0, len(p.published))
	for _, t := range p.published {
		tracks = append(tracks, t)
	}
	p.published = make(map[string]*PublishedTrack)
	p.mu.Unlock()

	for _, t := range tracks {
		t.Close()
		p.room.onTrackUnpublished(t)
	}
}

// Close 关闭参与者
func (p *Participant) Close() {
	p.closeOnce.Do(func() {
		close(p.closed)
		p.UnpublishAll()

		p.mu.Lock()
		locals := make(map[string]*webrtc.TrackLocalStaticRTP, len(p.subscribed))
		for sid, local := range p.subscribed {
			locals[sid] = local
		}
		p.subscribed = make(map[string]*webrtc.TrackLocalStaticRTP)
		p.mu.Unlock()

		for _, track := range p.room.PublishedTracks() {
			if _, ok := locals[track.SID()]; ok {
				track.RemoveSubscriber(p.sid)
			}
		}

		if err := p.pc.Close(); err != nil {
			logger.Debugw("关闭 PeerConnection 出错", "identity", p.identity, "error", err.Error())
		}
		p.room.removeParticipant(p)

		logger.Infow("参与者离开", "room", p.room.Name(), "identity", p.identity, "kind", p.kind.String())
	})
}
