package live

import (
	"errors"
	"sync"
	"time"

	"github.com/liuhailove/tc-base-go/protocol/logger"
)

var (
	// ErrRoomClosed 房间已关闭
	ErrRoomClosed = errors.New("房间已关闭")
	// ErrRoomFull 房间人数已满
	ErrRoomFull = errors.New("房间人数已满")
	// ErrRoomNotFound 房间不存在
	ErrRoomNotFound = errors.New("房间不存在")
	// ErrRoomExists 房间已存在
	ErrRoomExists = errors.New("房间已存在")
)

// Room 一个直播房间，房间内是「一对多」结构：
// 推流端（publisher）把轨道发上来，播放端（subscriber）订阅这些轨道
type Room struct {
	mu              sync.RWMutex
	sid             string
	name            string
	createdAt       time.Time
	metadata        string
	emptyTimeout    time.Duration
	maxParticipants int
	participants    map[string]*Participant
	tracks          map[string]*PublishedTrack
	closed          bool
	emptySince      time.Time

	manager *RoomManager
}

func newRoom(name string, emptyTimeout time.Duration, maxParticipants int, manager *RoomManager) *Room {
	return &Room{
		sid:             newID("RM"),
		name:            name,
		createdAt:       time.Now(),
		emptyTimeout:    emptyTimeout,
		maxParticipants: maxParticipants,
		participants:    make(map[string]*Participant),
		tracks:          make(map[string]*PublishedTrack),
		emptySince:      time.Now(),
		manager:         manager,
	}
}

// SID 房间ID
func (r *Room) SID() string { return r.sid }

// Name 房间名
func (r *Room) Name() string { return r.name }

// CreatedAt 创建时间
func (r *Room) CreatedAt() time.Time { return r.createdAt }

// Metadata 房间元数据
func (r *Room) Metadata() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.metadata
}

// SetMetadata 设置房间元数据
func (r *Room) SetMetadata(md string) {
	r.mu.Lock()
	r.metadata = md
	r.mu.Unlock()
}

// EmptyTimeout 空房间回收时间
func (r *Room) EmptyTimeout() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.emptyTimeout
}

// MaxParticipants 房间人数上限
func (r *Room) MaxParticipants() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.maxParticipants
}

// Join 参与者进入房间
func (r *Room) Join(identity, name string, kind ParticipantKind) (*Participant, error) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, ErrRoomClosed
	}
	if r.maxParticipants > 0 && len(r.participants) >= r.maxParticipants {
		r.mu.Unlock()
		return nil, ErrRoomFull
	}
	r.mu.Unlock()

	p, err := newParticipant(r, identity, name, kind, r.manager.api, r.manager.runtime)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	r.participants[p.SID()] = p
	r.emptySince = time.Time{}
	r.mu.Unlock()

	logger.Infow("参与者加入", "room", r.name, "identity", identity, "kind", kind.String(), "sid", p.SID())
	return p, nil
}

func (r *Room) removeParticipant(p *Participant) {
	r.mu.Lock()
	delete(r.participants, p.SID())
	if len(r.participants) == 0 {
		r.emptySince = time.Now()
	}
	empty := len(r.participants) == 0
	r.mu.Unlock()

	if empty {
		// 空房间交给 Manager 的回收协程处理，避免在这里删除自己
		logger.Debugw("房间已空", "room", r.name)
	}
}

// Participants 房间内所有参与者
func (r *Room) Participants() []*Participant {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*Participant, 0, len(r.participants))
	for _, p := range r.participants {
		out = append(out, p)
	}
	return out
}

// GetParticipantByIdentity 按身份查找参与者
func (r *Room) GetParticipantByIdentity(identity string) *Participant {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, p := range r.participants {
		if p.Identity() == identity {
			return p
		}
	}
	return nil
}

// NumParticipants 人数
func (r *Room) NumParticipants() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.participants)
}

// NumPublishers 推流端数量
func (r *Room) NumPublishers() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	n := 0
	for _, p := range r.participants {
		if p.Kind() == KindPublisher {
			n++
		}
	}
	return n
}

// PublishedTracks 房间内所有已发布轨道
func (r *Room) PublishedTracks() []*PublishedTrack {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*PublishedTrack, 0, len(r.tracks))
	for _, t := range r.tracks {
		out = append(out, t)
	}
	return out
}

// getTrack 按 SID 取轨道
func (r *Room) getTrack(sid string) *PublishedTrack {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tracks[sid]
}

// onTrackPublished 轨道发布后登记，晚于推流端进入的播放端会在 Join 时补齐
func (r *Room) onTrackPublished(track *PublishedTrack) {
	r.mu.Lock()
	r.tracks[track.SID()] = track
	r.mu.Unlock()

	// 已经连上的播放端无法在一次性 WHEP 握手中热加轨道，这里提示一下
	for _, p := range r.Participants() {
		if p.Kind() == KindSubscriber {
			logger.Warnw("播放端已连接后才出现的轨道，需要重新发起播放才能收到",
				nil, "room", r.name, "identity", p.Identity(), "track", track.SID())
		}
	}
}

func (r *Room) onTrackUnpublished(track *PublishedTrack) {
	r.mu.Lock()
	delete(r.tracks, track.SID())
	r.mu.Unlock()
}

// IsEmpty 是否空房间
func (r *Room) IsEmpty() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.participants) == 0
}

// EmptySince 空置开始时间
func (r *Room) EmptySince() time.Time {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.emptySince
}

// Close 关闭房间，断开所有参与者
func (r *Room) Close() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	r.closed = true
	participants := make([]*Participant, 0, len(r.participants))
	for _, p := range r.participants {
		participants = append(participants, p)
	}
	r.tracks = make(map[string]*PublishedTrack)
	r.mu.Unlock()

	for _, p := range participants {
		p.Close()
	}
	logger.Infow("房间关闭", "room", r.name, "sid", r.sid)
}
