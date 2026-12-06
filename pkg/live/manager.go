package live

import (
	"errors"
	"sync"
	"time"

	"github.com/pion/webrtc/v3"

	"github.com/liuhailove/tc-base-go/protocol/logger"
	"github.com/liuhailove/tc-server/pkg/config"
)

// 房间默认参数
const (
	defaultEmptyTimeout    = 60 * time.Second
	defaultMaxParticipants = 100
	roomGCInterval         = 10 * time.Second
)

// runtimeConfig PeerConnection 构建时需要的一组参数
type runtimeConfig struct {
	iceServers []webrtc.ICEServer
}

// RoomManager 单节点房间管理器，房间状态全部在内存里
type RoomManager struct {
	mu    sync.RWMutex
	rooms map[string]*Room

	api     *webrtc.API
	runtime *runtimeConfig
	config  *config.Config

	defaultEmptyTimeout    time.Duration
	defaultMaxParticipants int

	stopOnce sync.Once
	stopCh   chan struct{}
}

// NewRoomManager 创建房间管理器
func NewRoomManager(conf *config.Config) (*RoomManager, error) {
	api, err := NewWebRTCAPI(conf)
	if err != nil {
		return nil, err
	}

	m := &RoomManager{
		rooms:                  make(map[string]*Room),
		api:                    api,
		runtime:                &runtimeConfig{iceServers: iceServers(conf)},
		config:                 conf,
		defaultEmptyTimeout:    defaultEmptyTimeout,
		defaultMaxParticipants: defaultMaxParticipants,
		stopCh:                 make(chan struct{}),
	}

	if conf.Room.EmptyTimeout > 0 {
		m.defaultEmptyTimeout = time.Duration(conf.Room.EmptyTimeout) * time.Second
	}
	if conf.Room.MaxParticipants > 0 {
		m.defaultMaxParticipants = int(conf.Room.MaxParticipants)
	}
	return m, nil
}

// API 暴露共享的 webrtc.API，测试里复用
func (m *RoomManager) API() *webrtc.API { return m.api }

// Config 当前配置
func (m *RoomManager) Config() *config.Config { return m.config }

// Start 启动空房间回收协程
func (m *RoomManager) Start() {
	go m.gcLoop()
	logger.Infow("RoomManager 已启动", "emptyTimeout", m.defaultEmptyTimeout.String())
}

// Stop 停止管理器并关闭所有房间
func (m *RoomManager) Stop() {
	m.stopOnce.Do(func() {
		close(m.stopCh)
		for _, room := range m.Rooms() {
			room.Close()
		}
	})
}

// CreateRoom 显式创建房间
func (m *RoomManager) CreateRoom(name string, emptyTimeout time.Duration, maxParticipants int) (*Room, error) {
	if name == "" {
		return nil, errors.New("房间名不能为空")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rooms[name]; ok {
		return nil, ErrRoomExists
	}
	if emptyTimeout <= 0 {
		emptyTimeout = m.defaultEmptyTimeout
	}
	if maxParticipants <= 0 {
		maxParticipants = m.defaultMaxParticipants
	}
	room := newRoom(name, emptyTimeout, maxParticipants, m)
	m.rooms[name] = room
	logger.Infow("房间创建", "room", name, "sid", room.SID(), "maxParticipants", maxParticipants)
	return room, nil
}

// GetOrCreateRoom 取房间，不存在则按默认参数创建（对应 auto_create）
func (m *RoomManager) GetOrCreateRoom(name string) (*Room, error) {
	if name == "" {
		return nil, errors.New("房间名不能为空")
	}
	m.mu.RLock()
	room, ok := m.rooms[name]
	m.mu.RUnlock()
	if ok {
		return room, nil
	}

	return m.CreateRoom(name, m.defaultEmptyTimeout, m.defaultMaxParticipants)
}

// GetRoom 取房间
func (m *RoomManager) GetRoom(name string) *Room {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.rooms[name]
}

// DeleteRoom 删除房间
func (m *RoomManager) DeleteRoom(name string) error {
	m.mu.Lock()
	room, ok := m.rooms[name]
	if ok {
		delete(m.rooms, name)
	}
	m.mu.Unlock()
	if !ok {
		return ErrRoomNotFound
	}
	room.Close()
	return nil
}

// Rooms 所有房间
func (m *RoomManager) Rooms() []*Room {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*Room, 0, len(m.rooms))
	for _, r := range m.rooms {
		out = append(out, r)
	}
	return out
}

// NumRooms 房间数
func (m *RoomManager) NumRooms() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.rooms)
}

func (m *RoomManager) gcLoop() {
	ticker := time.NewTicker(roomGCInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case now := <-ticker.C:
			var expired []string
			m.mu.RLock()
			for name, room := range m.rooms {
				if !room.IsEmpty() {
					continue
				}
				since := room.EmptySince()
				if since.IsZero() {
					continue
				}
				if now.Sub(since) >= room.EmptyTimeout() {
					expired = append(expired, name)
				}
			}
			m.mu.RUnlock()

			for _, name := range expired {
				logger.Infow("回收空房间", "room", name)
				_ = m.DeleteRoom(name)
			}
		}
	}
}
