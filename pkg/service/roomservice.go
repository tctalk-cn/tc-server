package service

import (
	"context"
	"net/http"
	"time"

	"github.com/twitchtv/twirp"

	"github.com/liuhailove/tc-base-go/protocol/tc"
	"github.com/liuhailove/tc-server/pkg/live"
)

// RoomService 单节点的 room 服务，通过 twirp 协议提供 Room 的增删改查
// 与仓库原有的 tc.RoomService 协议保持一致，路径前缀 /twirp/tc.RoomService/
type RoomService struct {
	manager *live.RoomManager
}

// NewRoomService 创建 room 服务
func NewRoomService(manager *live.RoomManager) *RoomService {
	return &RoomService{manager: manager}
}

func (s *Server) roomServiceHandler() http.Handler {
	return tc.NewRoomServiceServer(NewRoomService(s.manager))
}

// CreateRoom 创建房间
func (r *RoomService) CreateRoom(ctx context.Context, request *tc.CreateRoomRequest) (*tc.Room, error) {
	if request.GetName() == "" {
		return nil, twirp.RequiredArgumentError("name")
	}
	room, err := r.manager.CreateRoom(
		request.GetName(),
		time.Duration(request.GetEmptyTimeout())*time.Second,
		int(request.GetMaxParticipants()),
	)
	if err != nil {
		return nil, twirp.NewError(twirp.AlreadyExists, "房间已存在: "+request.GetName())
	}
	if md := request.GetMetadata(); md != "" {
		room.SetMetadata(md)
	}
	return toRoomProto(room), nil
}

// ListRooms 列举房间
func (r *RoomService) ListRooms(ctx context.Context, request *tc.ListRoomsRequest) (*tc.ListRoomsResponse, error) {
	names := request.GetNames()
	rooms := make([]*tc.Room, 0)
	if len(names) == 0 {
		for _, room := range r.manager.Rooms() {
			rooms = append(rooms, toRoomProto(room))
		}
	} else {
		for _, name := range names {
			if room := r.manager.GetRoom(name); room != nil {
				rooms = append(rooms, toRoomProto(room))
			}
		}
	}
	return &tc.ListRoomsResponse{Rooms: rooms}, nil
}

// DeleteRoom 删除房间
func (r *RoomService) DeleteRoom(ctx context.Context, request *tc.DeleteRoomRequest) (*tc.DeleteRoomResponse, error) {
	if request.GetRoom() == "" {
		return nil, twirp.RequiredArgumentError("room")
	}
	if err := r.manager.DeleteRoom(request.GetRoom()); err != nil {
		return nil, twirp.NotFoundError(err.Error())
	}
	return &tc.DeleteRoomResponse{}, nil
}

// ListParticipants 列举参与者
func (r *RoomService) ListParticipants(ctx context.Context, request *tc.ListParticipantsRequest) (*tc.ListParticipantsResponse, error) {
	room := r.manager.GetRoom(request.GetRoom())
	if room == nil {
		return nil, twirp.NotFoundError("room not found")
	}
	participants := make([]*tc.ParticipantInfo, 0, room.NumParticipants())
	for _, p := range room.Participants() {
		participants = append(participants, toParticipantProto(p))
	}
	return &tc.ListParticipantsResponse{Participants: participants}, nil
}

// GetParticipant 获取参与者
func (r *RoomService) GetParticipant(ctx context.Context, identity *tc.RoomParticipantIdentity) (*tc.ParticipantInfo, error) {
	room := r.manager.GetRoom(identity.GetRoom())
	if room == nil {
		return nil, twirp.NotFoundError("room not found")
	}
	p := room.GetParticipantByIdentity(identity.GetIdentity())
	if p == nil {
		return nil, twirp.NotFoundError("participant not found")
	}
	return toParticipantProto(p), nil
}

// RemoveParticipant 移除参与者
func (r *RoomService) RemoveParticipant(ctx context.Context, identity *tc.RoomParticipantIdentity) (*tc.RemoveParticipantResponse, error) {
	room := r.manager.GetRoom(identity.GetRoom())
	if room == nil {
		return nil, twirp.NotFoundError("room not found")
	}
	p := room.GetParticipantByIdentity(identity.GetIdentity())
	if p == nil {
		return nil, twirp.NotFoundError("participant not found")
	}
	p.Close()
	return &tc.RemoveParticipantResponse{}, nil
}

// MutePublishedTrack 发布轨静音
// 当前版本按「断开该推流会话」以外的策略不处理静音，直接返回未实现，避免静默丢语义
func (r *RoomService) MutePublishedTrack(ctx context.Context, request *tc.MuteRoomTrackRequest) (*tc.MuteRoomTrackResponse, error) {
	return nil, twirp.NewError(twirp.Unimplemented, "MutePublishedTrack 暂未实现")
}

// UpdateParticipant 更新参与者元数据/名称
func (r *RoomService) UpdateParticipant(ctx context.Context, request *tc.UpdateParticipantRequest) (*tc.ParticipantInfo, error) {
	room := r.manager.GetRoom(request.GetRoom())
	if room == nil {
		return nil, twirp.NotFoundError("room not found")
	}
	p := room.GetParticipantByIdentity(request.GetIdentity())
	if p == nil {
		return nil, twirp.NotFoundError("participant not found")
	}
	if request.GetMetadata() != "" {
		p.SetMetadata(request.GetMetadata())
	}
	if request.GetName() != "" {
		p.SetName(request.GetName())
	}
	return toParticipantProto(p), nil
}

// UpdateSubscriptions 更新订阅关系
func (r *RoomService) UpdateSubscriptions(ctx context.Context, request *tc.UpdateSubscriptionsRequest) (*tc.UpdateSubscriptionsResponse, error) {
	return nil, twirp.NewError(twirp.Unimplemented, "UpdateSubscriptions 暂未实现，订阅关系由 WHEP 握手时一次性确定")
}

// SendData 发送数据
func (r *RoomService) SendData(ctx context.Context, request *tc.SendDataRequest) (*tc.SendDataResponse, error) {
	return nil, twirp.NewError(twirp.Unimplemented, "SendData 暂未实现")
}

// UpdateRoomMetadata 更新房间元数据
func (r *RoomService) UpdateRoomMetadata(ctx context.Context, request *tc.UpdateRoomMetadataRequest) (*tc.Room, error) {
	room := r.manager.GetRoom(request.GetRoom())
	if room == nil {
		return nil, twirp.NotFoundError("room not found")
	}
	room.SetMetadata(request.GetMetadata())
	return toRoomProto(room), nil
}

// ---------------------------------------------------------------- proto 映射

func toRoomProto(room *live.Room) *tc.Room {
	return &tc.Room{
		Sid:             room.SID(),
		Name:            room.Name(),
		EmptyTimeout:    uint32(room.EmptyTimeout() / time.Second),
		MaxParticipants: uint32(room.MaxParticipants()),
		CreationTime:    room.CreatedAt().Unix(),
		Metadata:        room.Metadata(),
		NumParticipants: uint32(room.NumParticipants()),
		NumPublishers:   uint32(room.NumPublishers()),
	}
}

func toParticipantProto(p *live.Participant) *tc.ParticipantInfo {
	tracks := make([]*tc.TrackInfo, 0)
	for _, t := range p.PublishedTracks() {
		trackType := tc.TrackType_VIDEO
		if t.Kind() == "audio" {
			trackType = tc.TrackType_AUDIO
		}
		tracks = append(tracks, &tc.TrackInfo{
			Sid:      t.SID(),
			Type:     trackType,
			Name:     t.SID(),
			MimeType: t.Codec().MimeType,
		})
	}

	return &tc.ParticipantInfo{
		Sid:         p.SID(),
		Identity:    p.Identity(),
		Name:        p.Name(),
		State:       tc.ParticipantInfo_ACTIVE,
		Tracks:      tracks,
		Metadata:    p.Metadata(),
		JoinedAt:    p.CreatedAt().Unix(),
		IsPublisher: p.Kind() == live.KindPublisher,
		Permission: &tc.ParticipantPermission{
			CanPublish:   p.Kind() == live.KindPublisher,
			CanSubscribe: p.Kind() == live.KindSubscriber,
		},
	}
}
