package service

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/liuhailove/tc-server/pkg/live"
)

// newSessionID 生成会话ID
func newSessionID() string {
	buf := make([]byte, 10)
	if _, err := rand.Read(buf); err != nil {
		return hex.EncodeToString([]byte(time.Now().Format("150405.000000")))
	}
	return hex.EncodeToString(buf)
}

type participantDTO struct {
	SID      string            `json:"sid"`
	Identity string            `json:"identity"`
	Name     string            `json:"name,omitempty"`
	Kind     string            `json:"kind"`
	JoinedAt time.Time         `json:"joinedAt"`
	Metadata string            `json:"metadata,omitempty"`
	Tracks   []live.TrackStats `json:"tracks"`
}

type roomDTO struct {
	Name            string            `json:"name"`
	SID             string            `json:"sid"`
	CreatedAt       time.Time         `json:"createdAt"`
	NumParticipants int               `json:"numParticipants"`
	NumPublishers   int               `json:"numPublishers"`
	Metadata        string            `json:"metadata,omitempty"`
	Participants    []participantDTO  `json:"participants"`
	Tracks          []live.TrackStats `json:"tracks"`
}

type tokenRequest struct {
	Room         string `json:"room"`
	Identity     string `json:"identity"`
	Name         string `json:"name"`
	CanPublish   *bool  `json:"canPublish"`
	CanSubscribe *bool  `json:"canSubscribe"`
	TTLSeconds   int    `json:"ttlSeconds"`
}

type tokenResponse struct {
	Token      string    `json:"token"`
	Room       string    `json:"room"`
	Identity   string    `json:"identity"`
	ExpiresAt  time.Time `json:"expiresAt"`
	PublishURL string    `json:"publishUrl"`
	PlayURL    string    `json:"playUrl"`
}

func toRoomDTO(room *live.Room) roomDTO {
	participants := make([]participantDTO, 0, room.NumParticipants())
	for _, p := range room.Participants() {
		tracks := make([]live.TrackStats, 0)
		for _, t := range p.PublishedTracks() {
			tracks = append(tracks, t.Stats())
		}
		participants = append(participants, participantDTO{
			SID:      p.SID(),
			Identity: p.Identity(),
			Name:     p.Name(),
			Kind:     p.Kind().String(),
			JoinedAt: p.CreatedAt(),
			Metadata: p.Metadata(),
			Tracks:   tracks,
		})
	}

	tracks := make([]live.TrackStats, 0)
	for _, t := range room.PublishedTracks() {
		tracks = append(tracks, t.Stats())
	}

	return roomDTO{
		Name:            room.Name(),
		SID:             room.SID(),
		CreatedAt:       room.CreatedAt(),
		NumParticipants: room.NumParticipants(),
		NumPublishers:   room.NumPublishers(),
		Metadata:        room.Metadata(),
		Participants:    participants,
		Tracks:          tracks,
	}
}

func writeJSON(w http.ResponseWriter, status int, body interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if body != nil {
		_ = json.NewEncoder(w).Encode(body)
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// apiAuth 简单校验 X-API-Key，对齐内部系统调用
func (s *Server) apiAuth(r *http.Request) bool {
	if !s.verifier.Enabled() {
		return true
	}
	key := r.Header.Get("X-API-Key")
	if key == "" {
		if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
			key = strings.TrimPrefix(header, "Bearer ")
		}
	}
	for k := range s.verifier.keys {
		if k == key {
			return true
		}
	}
	return false
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status": "ok",
		"rooms":  s.manager.NumRooms(),
		"uptime": time.Since(s.startedAt).Round(time.Second).String(),
	})
}

func (s *Server) handleListRooms(w http.ResponseWriter, r *http.Request) {
	if !s.apiAuth(r) {
		writeError(w, http.StatusUnauthorized, "api key 无效")
		return
	}
	rooms := s.manager.Rooms()
	out := make([]roomDTO, 0, len(rooms))
	for _, room := range rooms {
		out = append(out, toRoomDTO(room))
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"rooms": out, "total": len(out)})
}

func (s *Server) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	if !s.apiAuth(r) {
		writeError(w, http.StatusUnauthorized, "api key 无效")
		return
	}

	var req struct {
		Name            string `json:"name"`
		EmptyTimeout    int    `json:"emptyTimeout"`
		MaxParticipants int    `json:"maxParticipants"`
		Metadata        string `json:"metadata"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体解析失败")
		return
	}
	if req.Name == "" {
		writeError(w, http.StatusBadRequest, "name 不能为空")
		return
	}

	if existing := s.manager.GetRoom(req.Name); existing != nil {
		writeError(w, http.StatusConflict, "房间已存在")
		return
	}

	room, err := s.manager.CreateRoom(req.Name, time.Duration(req.EmptyTimeout)*time.Second, req.MaxParticipants)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	room.SetMetadata(req.Metadata)
	writeJSON(w, http.StatusCreated, toRoomDTO(room))
}

func (s *Server) handleGetRoom(w http.ResponseWriter, r *http.Request) {
	if !s.apiAuth(r) {
		writeError(w, http.StatusUnauthorized, "api key 无效")
		return
	}
	room := s.manager.GetRoom(r.PathValue("name"))
	if room == nil {
		writeError(w, http.StatusNotFound, "房间不存在")
		return
	}
	writeJSON(w, http.StatusOK, toRoomDTO(room))
}

func (s *Server) handleDeleteRoom(w http.ResponseWriter, r *http.Request) {
	if !s.apiAuth(r) {
		writeError(w, http.StatusUnauthorized, "api key 无效")
		return
	}
	if err := s.manager.DeleteRoom(r.PathValue("name")); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleListStreams 返回直播流状态，直播中 = 有推流端且有轨道
func (s *Server) handleListStreams(w http.ResponseWriter, r *http.Request) {
	if !s.apiAuth(r) {
		writeError(w, http.StatusUnauthorized, "api key 无效")
		return
	}

	roomName := r.URL.Query().Get("room")
	rooms := s.manager.Rooms()
	if roomName != "" {
		room := s.manager.GetRoom(roomName)
		if room == nil {
			writeError(w, http.StatusNotFound, "房间不存在")
			return
		}
		rooms = []*live.Room{room}
	}

	type streamDTO struct {
		Room       string            `json:"room"`
		Live       bool              `json:"live"`
		Publishers int               `json:"publishers"`
		Viewers    int               `json:"viewers"`
		Tracks     []live.TrackStats `json:"tracks"`
	}

	out := make([]streamDTO, 0, len(rooms))
	for _, room := range rooms {
		tracks := room.PublishedTracks()
		stats := make([]live.TrackStats, 0, len(tracks))
		isLive := false
		for _, t := range tracks {
			st := t.Stats()
			stats = append(stats, st)
			if st.Packets > 0 {
				isLive = true
			}
		}
		out = append(out, streamDTO{
			Room:       room.Name(),
			Live:       isLive,
			Publishers: room.NumPublishers(),
			Viewers:    room.NumParticipants() - room.NumPublishers(),
			Tracks:     stats,
		})
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"streams": out})
}

// handleIssueToken 签发推流/播放凭证，Java 侧(talk-live)直接调这个接口
func (s *Server) handleIssueToken(w http.ResponseWriter, r *http.Request) {
	if !s.apiAuth(r) {
		writeError(w, http.StatusUnauthorized, "api key 无效")
		return
	}
	if !s.verifier.Enabled() {
		writeError(w, http.StatusBadRequest, "服务端未配置 api key，无法签发 token")
		return
	}

	var req tokenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "请求体解析失败")
		return
	}
	if req.Room == "" || req.Identity == "" {
		writeError(w, http.StatusBadRequest, "room 与 identity 不能为空")
		return
	}

	canPublish := true
	if req.CanPublish != nil {
		canPublish = *req.CanPublish
	}
	canSubscribe := true
	if req.CanSubscribe != nil {
		canSubscribe = *req.CanSubscribe
	}

	ttl := time.Duration(req.TTLSeconds) * time.Second
	token, expiresAt, err := s.verifier.Issue(req.Identity, req.Name, req.Room, canPublish, canSubscribe, ttl)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	query := "room=" + req.Room + "&identity=" + req.Identity + "&token=" + token
	writeJSON(w, http.StatusOK, tokenResponse{
		Token:      token,
		Room:       req.Room,
		Identity:   req.Identity,
		ExpiresAt:  expiresAt,
		PublishURL: absoluteURL(r, "/whip/publish") + "?" + query,
		PlayURL:    absoluteURL(r, "/whep/play") + "?" + query,
	})
}
