package service

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/go-jose/go-jose/v3/jwt"

	"github.com/liuhailove/tc-base-go/protocol/auth"
)

// 默认 token 有效期
const defaultTokenTTL = 6 * time.Hour

// TokenVerifier 负责签发和校验参与者的 JWT
// JWT 与 tc-base-go 的 auth.AccessToken 完全兼容（HS256，iss=apiKey，sub=identity）
type TokenVerifier struct {
	keys map[string]string
}

// NewTokenVerifier 传入 apiKey -> apiSecret
func NewTokenVerifier(keys map[string]string) *TokenVerifier {
	clean := make(map[string]string, len(keys))
	for k, v := range keys {
		if k != "" && v != "" {
			clean[k] = v
		}
	}
	return &TokenVerifier{keys: clean}
}

// Enabled 是否开启鉴权（没配置 key 就是开发模式）
func (v *TokenVerifier) Enabled() bool { return len(v.keys) > 0 }

// Verify 校验 token 并返回授权信息
func (v *TokenVerifier) Verify(token string) (*auth.ClaimGrants, error) {
	if token == "" {
		return nil, errors.New("缺少推流/播放凭证 token")
	}

	parsed, err := jwt.ParseSigned(token)
	if err != nil {
		return nil, fmt.Errorf("token 解析失败: %w", err)
	}

	std := &jwt.Claims{}
	// 先不校验地读出 iss，用 iss 定位对应的 secret
	if err := parsed.UnsafeClaimsWithoutVerification(std); err != nil {
		return nil, fmt.Errorf("token 读取失败: %w", err)
	}
	secret, ok := v.keys[std.Issuer]
	if !ok {
		return nil, fmt.Errorf("未知的 api key: %s", std.Issuer)
	}

	grants := &auth.ClaimGrants{}
	if err := parsed.Claims([]byte(secret), std, grants); err != nil {
		return nil, errors.New("token 签名校验失败")
	}
	if err := std.Validate(jwt.Expected{Time: time.Now()}); err != nil {
		return nil, fmt.Errorf("token 已过期或尚未生效: %w", err)
	}

	grants.Identity = std.Subject
	return grants, nil
}

// Issue 签发 token，返回 token 与过期时间
func (v *TokenVerifier) Issue(identity, name, room string, canPublish, canSubscribe bool, ttl time.Duration) (string, time.Time, error) {
	if !v.Enabled() {
		return "", time.Time{}, errors.New("未配置 api key，无法签发 token")
	}
	if ttl <= 0 {
		ttl = defaultTokenTTL
	}

	// 多 key 时固定用字典序第一个，保证同一次部署签发出的 iss 稳定
	keys := make([]string, 0, len(v.keys))
	for k := range v.keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	apiKey := keys[0]

	at := auth.NewAccessToken(apiKey, v.keys[apiKey]).
		SetIdentity(identity).
		SetValidFor(ttl).
		AddGrant(&auth.VideoGrant{
			RoomJoin:       true,
			Room:           room,
			CanPublish:     &canPublish,
			CanSubscribe:   &canSubscribe,
			CanPublishData: &canPublish,
		})
	if name != "" {
		at.SetName(name)
	}

	token, err := at.ToJWT()
	if err != nil {
		return "", time.Time{}, err
	}
	return token, time.Now().Add(ttl), nil
}

// checkGrant 校验 token 里的房间和权限
func checkGrant(grants *auth.ClaimGrants, identity, room string, needPublish bool) error {
	if grants == nil {
		return nil
	}
	if grants.Identity != "" && identity != "" && grants.Identity != identity {
		return errors.New("token 中的身份与请求身份不一致")
	}
	if grants.Video != nil {
		if grants.Video.Room != "" && grants.Video.Room != room {
			return fmt.Errorf("token 不允许进入房间 %s", room)
		}
		if needPublish {
			if grants.Video.CanPublish != nil && !*grants.Video.CanPublish {
				return errors.New("token 不具备推流权限")
			}
		} else {
			if grants.Video.CanSubscribe != nil && !*grants.Video.CanSubscribe {
				return errors.New("token 不具备播放权限")
			}
		}
	}
	return nil
}
