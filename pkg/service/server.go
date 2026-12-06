package service

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pion/webrtc/v3"

	"github.com/liuhailove/tc-base-go/protocol/auth"
	"github.com/liuhailove/tc-base-go/protocol/logger"
	"github.com/liuhailove/tc-server/pkg/live"
)

const (
	// maxSDPBodySize SDP 请求体上限
	maxSDPBodySize = 1 << 20
	// defaultGatherTimeout 等待 ICE 收集完成的兜底时间
	defaultGatherTimeout = 3 * time.Second
)

// session 一次推流/播放会话，对应一个 Participant
type session struct {
	participant *live.Participant
	room        string
	kind        live.ParticipantKind
	createdAt   time.Time
}

// Server 直播网关：WHIP 推流、WHEP 播放、REST 管理接口、内置推流页面
type Server struct {
	manager   *live.RoomManager
	verifier  *TokenVerifier
	startedAt time.Time

	sessions sync.Map // sessionID -> *session
}

// NewServer 创建网关
func NewServer(manager *live.RoomManager, verifier *TokenVerifier) *Server {
	return &Server{
		manager:   manager,
		verifier:  verifier,
		startedAt: time.Now(),
	}
}

// Handler 组装路由
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	// WHIP：推流
	mux.HandleFunc("POST /whip/publish", s.handlePublish)
	mux.HandleFunc("PATCH /whip/session/{sid}", s.handleTrickle)
	mux.HandleFunc("DELETE /whip/session/{sid}", s.handleSessionDelete)

	// WHEP：播放
	mux.HandleFunc("POST /whep/play", s.handlePlay)
	mux.HandleFunc("PATCH /whep/session/{sid}", s.handleTrickle)
	mux.HandleFunc("DELETE /whep/session/{sid}", s.handleSessionDelete)

	// 健康检查与 REST
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("GET /api/v1/live/rooms", s.handleListRooms)
	mux.HandleFunc("POST /api/v1/live/rooms", s.handleCreateRoom)
	mux.HandleFunc("GET /api/v1/live/rooms/{name}", s.handleGetRoom)
	mux.HandleFunc("DELETE /api/v1/live/rooms/{name}", s.handleDeleteRoom)
	mux.HandleFunc("GET /api/v1/live/streams", s.handleListStreams)
	mux.HandleFunc("POST /api/v1/live/tokens", s.handleIssueToken)

	// Twirp 风格房间服务，保持仓库原有协议一致
	mux.Handle("/twirp/", s.roomServiceHandler())

	// 内置页面（浏览器推流/播放）
	mux.Handle("/", webHandler())

	return withCORS(mux)
}

// ---------------------------------------------------------------- WHIP / WHEP

func (s *Server) handlePublish(w http.ResponseWriter, r *http.Request) {
	s.handleIngest(w, r, live.KindPublisher)
}

func (s *Server) handlePlay(w http.ResponseWriter, r *http.Request) {
	s.handleIngest(w, r, live.KindSubscriber)
}

func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request, kind live.ParticipantKind) {
	query := r.URL.Query()
	roomName := strings.TrimSpace(query.Get("room"))
	if roomName == "" {
		http.Error(w, "缺少 room 参数", http.StatusBadRequest)
		return
	}

	identity := strings.TrimSpace(query.Get("identity"))
	name := strings.TrimSpace(query.Get("name"))

	grants, err := s.authorize(r, identity, roomName, kind == live.KindPublisher)
	if err != nil {
		logger.Warnw("鉴权失败", err, "room", roomName, "identity", identity)
		http.Error(w, err.Error(), http.StatusUnauthorized)
		return
	}
	if identity == "" && grants != nil {
		identity = grants.Identity
	}
	if identity == "" {
		identity = "guest_" + newSessionID()[:8]
	}

	offer, err := readOffer(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	room, err := s.manager.GetOrCreateRoom(roomName)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	participant, err := room.Join(identity, name, kind)
	if err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	answer, err := participant.HandleOffer(offer)
	if err != nil {
		participant.Close()
		logger.Warnw("SDP 协商失败", err,
			"room", roomName,
			"identity", identity,
			"offerLen", len(offer.SDP),
			"offerHead", firstLine(offer.SDP),
		)
		http.Error(w, fmt.Sprintf("SDP 协商失败: %v (offerLen=%d, head=%q)", err, len(offer.SDP), firstLine(offer.SDP)), http.StatusBadRequest)
		return
	}

	sid := newSessionID()
	s.sessions.Store(sid, &session{
		participant: participant,
		room:        roomName,
		kind:        kind,
		createdAt:   time.Now(),
	})

	prefix := "/whip/session/"
	if kind == live.KindSubscriber {
		prefix = "/whep/session/"
	}

	w.Header().Set("Content-Type", "application/sdp")
	w.Header().Set("Location", absoluteURL(r, prefix+sid))
	w.Header().Set("Access-Control-Expose-Headers", "Location")
	w.WriteHeader(http.StatusCreated)
	_, _ = io.WriteString(w, answer.SDP)

	logger.Infow("会话建立",
		"room", roomName,
		"identity", identity,
		"kind", kind.String(),
		"session", sid,
		"remote", clientIP(r),
	)
}

// handleTrickle 处理 PATCH trickle ICE（ffmpeg / OBS 会用到）
func (s *Server) handleTrickle(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	value, ok := s.sessions.Load(sid)
	if !ok {
		http.Error(w, "会话不存在", http.StatusNotFound)
		return
	}
	sess := value.(*session)

	body, err := io.ReadAll(io.LimitReader(r.Body, maxSDPBodySize))
	if err != nil {
		http.Error(w, "读取请求体失败", http.StatusBadRequest)
		return
	}

	count := 0
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "a=")
		if !strings.HasPrefix(line, "candidate:") {
			continue
		}
		if err := sess.participant.AddICECandidate(webrtc.ICECandidateInit{Candidate: line}); err != nil {
			logger.Debugw("添加 ICE 候选失败", "session", sid, "error", err.Error())
			continue
		}
		count++
	}

	logger.Debugw("处理 trickle ICE", "session", sid, "candidates", count)
	w.WriteHeader(http.StatusNoContent)
}

// handleSessionDelete 停止推流/播放
func (s *Server) handleSessionDelete(w http.ResponseWriter, r *http.Request) {
	sid := r.PathValue("sid")
	value, ok := s.sessions.LoadAndDelete(sid)
	if !ok {
		http.Error(w, "会话不存在", http.StatusNotFound)
		return
	}
	sess := value.(*session)
	sess.participant.Close()
	logger.Infow("会话结束", "room", sess.room, "identity", sess.participant.Identity(), "session", sid)
	w.WriteHeader(http.StatusOK)
}

// ---------------------------------------------------------------- 通用工具

func (s *Server) authorize(r *http.Request, identity, room string, needPublish bool) (*auth.ClaimGrants, error) {
	if !s.verifier.Enabled() {
		return nil, nil
	}

	token := r.URL.Query().Get("token")
	if token == "" {
		if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
			token = strings.TrimPrefix(header, "Bearer ")
		}
	}

	grants, err := s.verifier.Verify(token)
	if err != nil {
		return nil, err
	}
	if err := checkGrant(grants, identity, room, needPublish); err != nil {
		return nil, err
	}
	return grants, nil
}

func readOffer(r *http.Request) (webrtc.SessionDescription, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxSDPBodySize))
	if err != nil {
		return webrtc.SessionDescription{}, errors.New("读取 SDP 失败")
	}
	sdp := strings.TrimSpace(string(body))
	if sdp == "" || !strings.Contains(sdp, "v=0") {
		return webrtc.SessionDescription{}, errors.New("请求体不是合法的 SDP offer")
	}
	return webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: sdp}, nil
}

func absoluteURL(r *http.Request, path string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = proto
	}
	host := r.Host
	if forwarded := r.Header.Get("X-Forwarded-Host"); forwarded != "" {
		host = forwarded
	}
	return fmt.Sprintf("%s://%s%s", scheme, host, path)
}

// firstLine 取 SDP 首行，排查问题时打印
func firstLine(sdp string) string {
	if idx := strings.IndexByte(sdp, '\n'); idx > 0 {
		return strings.TrimSpace(sdp[:idx])
	}
	if len(sdp) > 40 {
		return sdp[:40]
	}
	return sdp
}

func clientIP(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		return strings.Split(forwarded, ",")[0]
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "" {
			origin = "*"
		}
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Methods", "POST, PATCH, DELETE, GET, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, If-Match")
		w.Header().Set("Access-Control-Expose-Headers", "Location, ETag")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
