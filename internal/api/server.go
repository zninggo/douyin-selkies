// Package api exposes the Douyin read/write surface over HTTP for agents.
// Every call is paced by internal/gate; writes are additionally serialized
// and tripped on risk signals.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zninggo/douyin-selkies/internal/dy"
	"github.com/zninggo/douyin-selkies/internal/gate"
)

// Backend is the subset of *dy.Client the API uses. A fake implements it in tests.
type Backend interface {
	SignedIn() bool
	Feed() ([]dy.Video, error)
	Video(id string) (dy.Video, error)
	Profile(secUID string) (dy.User, error)
	Self() (dy.User, error)
	Comments(videoID string) ([]dy.Comment, error)

	SetLiked(id string, on bool) error
	SetSaved(id string, awemeType int, on bool) error
	SetFollowed(uid string, on bool) (int, error)
	SetWatchLater(id string, on bool) error
	SetCommentLiked(videoID, cid string, reply, on bool) error
	PublishComment(videoID, text string) (dy.Comment, error)

	SyncFromPage() error
	OpenLogin() error
	RefreshGuard() error
	IdentityReport() dy.IdentityReport

	Collected() ([]dy.Video, error)
	CollectFolders() ([]dy.CollectFolder, error)
	CreateCollectFolder(name string, public bool) (dy.CollectFolder, error)
	PutInCollectFolder(videoID, folderID, folderName string, selected []string) error
	CollectedMixes() ([]dy.CollectedMix, error)
	MixVideos(mixID string) ([]dy.Video, error)
	WatchLater() ([]dy.Video, error)
	History() ([]dy.Video, error)
	Liked(secUID string) ([]dy.Video, error)
	Posts(secUID string) ([]dy.Video, error)
	FollowFeed() ([]dy.Video, error)
	FriendFeed() ([]dy.Video, error)
	Notices() ([]dy.Notice, error)
	Unread() (int, error)
	MarkNotInterested(id string) error
	SetRecommended(id string, on bool) error

	Chats() ([]dy.Chat, error)
	SendDirectMessage(chatID, text string) (dy.Message, error)
	ShareFriends() ([]dy.Sharee, error)
	ShareVideo(videoID, targetID string, dry bool) error
}

// Server is the HTTP API.
type Server struct {
	Backend         Backend
	Gate            *gate.Gate
	Token           string
	AllowHighRiskIM bool // opt-in guard for /v1/douyin/im/send (webpack inject) and /v1/douyin/im/share (fetch/XHR hook)

	adminMu    sync.Mutex
	lastAdmin  time.Time
	dedupeMu   sync.Mutex
	recentText map[string]time.Time
}

const (
	maxCommentRunes = 500
	maxDMRunes      = 1000
	dedupeWindow    = 10 * time.Minute
	adminMinGap     = 2 * time.Second
)

func (s *Server) checkDuplicateText(scope, target, text string) bool {
	key := scope + "\x00" + target + "\x00" + strings.TrimSpace(text)
	now := time.Now()
	s.dedupeMu.Lock()
	defer s.dedupeMu.Unlock()
	for k, ts := range s.recentText {
		if now.Sub(ts) >= dedupeWindow {
			delete(s.recentText, k)
		}
	}
	if ts, ok := s.recentText[key]; ok && now.Sub(ts) < dedupeWindow {
		return true
	}
	return false
}

func (s *Server) recordSentText(scope, target, text string) {
	key := scope + "\x00" + target + "\x00" + strings.TrimSpace(text)
	s.dedupeMu.Lock()
	if s.recentText == nil {
		s.recentText = make(map[string]time.Time)
	}
	s.recentText[key] = time.Now()
	s.dedupeMu.Unlock()
}

func (s *Server) tryAdminOp() bool {
	s.adminMu.Lock()
	defer s.adminMu.Unlock()
	if !s.lastAdmin.IsZero() && time.Since(s.lastAdmin) < adminMinGap {
		return false
	}
	s.lastAdmin = time.Now()
	return true
}

// Handler builds the mux.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /v1/gate/status", s.auth(s.gateStatus))
	mux.HandleFunc("POST /v1/gate/reset", s.auth(s.gateReset))

	mux.HandleFunc("GET /v1/douyin/feed", s.auth(s.feed))
	mux.HandleFunc("GET /v1/douyin/video", s.auth(s.video))
	mux.HandleFunc("GET /v1/douyin/profile", s.auth(s.profile))
	mux.HandleFunc("GET /v1/douyin/self", s.auth(s.self))
	mux.HandleFunc("GET /v1/douyin/comments", s.auth(s.comments))

	mux.HandleFunc("POST /v1/douyin/like", s.auth(s.like))
	mux.HandleFunc("POST /v1/douyin/favorite", s.auth(s.favorite))
	mux.HandleFunc("POST /v1/douyin/follow", s.auth(s.follow))
	mux.HandleFunc("POST /v1/douyin/watch-later", s.auth(s.watchLater))
	mux.HandleFunc("POST /v1/douyin/comment-like", s.auth(s.commentLike))
	mux.HandleFunc("POST /v1/douyin/comment", s.auth(s.comment))

	mux.HandleFunc("POST /v1/douyin/login/open", s.auth(s.loginOpen))
	mux.HandleFunc("POST /v1/douyin/session/sync", s.auth(s.sessionSync))
	mux.HandleFunc("POST /v1/douyin/guard/refresh", s.auth(s.guardRefresh))
	mux.HandleFunc("GET /v1/douyin/identity", s.auth(s.identity))

	mux.HandleFunc("GET /v1/douyin/collected", s.auth(s.collected))
	mux.HandleFunc("GET /v1/douyin/collect-folders", s.auth(s.collectFolders))
	mux.HandleFunc("POST /v1/douyin/collect-folders", s.auth(s.createCollectFolder))
	mux.HandleFunc("POST /v1/douyin/collect-folders/move", s.auth(s.moveToCollectFolder))
	mux.HandleFunc("GET /v1/douyin/mixes", s.auth(s.mixes))
	mux.HandleFunc("GET /v1/douyin/mix/videos", s.auth(s.mixVideos))
	mux.HandleFunc("GET /v1/douyin/watch-later", s.auth(s.watchLaterList))
	mux.HandleFunc("GET /v1/douyin/history", s.auth(s.history))
	mux.HandleFunc("GET /v1/douyin/liked", s.auth(s.liked))
	mux.HandleFunc("GET /v1/douyin/posts", s.auth(s.posts))
	mux.HandleFunc("GET /v1/douyin/follow-feed", s.auth(s.followFeed))
	mux.HandleFunc("GET /v1/douyin/friend-feed", s.auth(s.friendFeed))
	mux.HandleFunc("GET /v1/douyin/notices", s.auth(s.notices))
	mux.HandleFunc("GET /v1/douyin/unread", s.auth(s.unread))
	mux.HandleFunc("POST /v1/douyin/not-interested", s.auth(s.notInterested))
	mux.HandleFunc("POST /v1/douyin/recommend", s.auth(s.recommend))

	mux.HandleFunc("GET /v1/douyin/im/chats", s.auth(s.imChats))
	mux.HandleFunc("POST /v1/douyin/im/send", s.auth(s.imSend))
	mux.HandleFunc("GET /v1/douyin/im/share-friends", s.auth(s.imShareFriends))
	mux.HandleFunc("POST /v1/douyin/im/share", s.auth(s.imShare))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Token != "" {
			got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
				writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid token")
				return
			}
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, kind, msg string) {
	writeJSON(w, code, map[string]any{"error": kind, "message": msg})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return false
	}
	return true
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	open, why, until := s.Gate.Breaker()
	writeJSON(w, http.StatusOK, map[string]any{
		"signedIn": s.Backend.SignedIn(),
		"breaker":  map[string]any{"open": open, "reason": why, "until": until},
	})
}

func (s *Server) gateStatus(w http.ResponseWriter, _ *http.Request) {
	open, why, until := s.Gate.Breaker()
	writeJSON(w, http.StatusOK, map[string]any{"open": open, "reason": why, "until": until})
}

func (s *Server) gateReset(w http.ResponseWriter, _ *http.Request) {
	s.Gate.Reset()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) read(w http.ResponseWriter, r *http.Request, fn func() (any, error)) {
	var out any
	err := s.Gate.DoRead(r.Context(), func() error {
		var e error
		out, e = fn()
		return e
	})
	if err != nil {
		code := http.StatusBadGateway
		kind := "upstream"
		if errors.Is(err, gate.ErrBreakerOpen) {
			code = http.StatusServiceUnavailable
			kind = "breaker_open"
		}
		writeErr(w, code, kind, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) write(w http.ResponseWriter, r *http.Request, fn func() (any, error)) {
	if !s.Backend.SignedIn() {
		writeErr(w, http.StatusUnauthorized, "not_signed_in", "尚未登录抖音，请先扫码登录并同步会话")
		return
	}
	var out any
	err := s.Gate.DoWrite(r.Context(), func() error {
		var e error
		out, e = fn()
		return e
	})
	if err != nil {
		code := http.StatusBadGateway
		if errors.Is(err, gate.ErrBreakerOpen) {
			code = http.StatusServiceUnavailable
		}
		writeErr(w, code, "write_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

type videoSummary struct {
	ID       string `json:"id"`
	Desc     string `json:"desc"`
	Author   string `json:"author"`
	AuthorID string `json:"author_id"`
	Duration string `json:"duration"`
	Likes    int    `json:"likes"`
	Comments int    `json:"comments"`
	Collects int    `json:"collects"`
	Shares   int    `json:"shares"`
	PlayURL  string `json:"play_url,omitempty"`
}

func summarize(v dy.Video) videoSummary {
	return videoSummary{ID: v.ID, Desc: v.Desc, Author: v.Author, AuthorID: v.AuthorID,
		Duration: v.Duration.String(), Likes: v.Likes, Comments: v.Comments,
		Collects: v.Collects, Shares: v.Shares, PlayURL: v.PlayURL}
}

func summarizeAll(vs []dy.Video) []videoSummary {
	out := make([]videoSummary, 0, len(vs))
	for _, v := range vs {
		out = append(out, summarize(v))
	}
	return out
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.Feed()
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) video(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "id required")
		return
	}
	s.read(w, r, func() (any, error) {
		v, err := s.Backend.Video(id)
		return summarize(v), err
	})
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	sec := r.URL.Query().Get("sec_uid")
	if sec == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "sec_uid required")
		return
	}
	s.read(w, r, func() (any, error) { return s.Backend.Profile(sec) })
}

func (s *Server) self(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) { return s.Backend.Self() })
}

type commentSummary struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Author   string `json:"author"`
	AuthorID string `json:"author_id"`
	Likes    int    `json:"likes"`
	Replies  int    `json:"replies"`
}

func summarizeComments(cs []dy.Comment) []commentSummary {
	out := make([]commentSummary, 0, len(cs))
	for _, c := range cs {
		out = append(out, commentSummary{ID: c.ID, Text: c.Text, Author: c.Author, AuthorID: c.AuthorID, Likes: c.Likes, Replies: c.Replies})
	}
	return out
}

func (s *Server) comments(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	if id == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "id required")
		return
	}
	s.read(w, r, func() (any, error) {
		cs, err := s.Backend.Comments(id)
		return map[string]any{"items": summarizeComments(cs)}, err
	})
}

func (s *Server) like(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ID string `json:"id"`
		On *bool  `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.ID == "" || b.On == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "id and on required")
		return
	}
	s.write(w, r, func() (any, error) { return map[string]any{"ok": true}, s.Backend.SetLiked(b.ID, *b.On) })
}

func (s *Server) favorite(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ID        string `json:"id"`
		AwemeType int    `json:"aweme_type"`
		On        *bool  `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.ID == "" || b.On == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "id and on required")
		return
	}
	s.write(w, r, func() (any, error) { return map[string]any{"ok": true}, s.Backend.SetSaved(b.ID, b.AwemeType, *b.On) })
}

func (s *Server) follow(w http.ResponseWriter, r *http.Request) {
	var b struct {
		UID string `json:"uid"`
		On  *bool  `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.UID == "" || b.On == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "uid and on required")
		return
	}
	s.write(w, r, func() (any, error) {
		status, err := s.Backend.SetFollowed(b.UID, *b.On)
		return map[string]any{"follow_status": status}, err
	})
}

func (s *Server) watchLater(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ID string `json:"id"`
		On *bool  `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.ID == "" || b.On == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "id and on required")
		return
	}
	s.write(w, r, func() (any, error) { return map[string]any{"ok": true}, s.Backend.SetWatchLater(b.ID, *b.On) })
}

func (s *Server) commentLike(w http.ResponseWriter, r *http.Request) {
	var b struct {
		VideoID string `json:"video_id"`
		CID     string `json:"cid"`
		Reply   bool   `json:"reply"`
		On      *bool  `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.VideoID == "" || b.CID == "" || b.On == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "video_id, cid and on required")
		return
	}
	s.write(w, r, func() (any, error) {
		return map[string]any{"ok": true}, s.Backend.SetCommentLiked(b.VideoID, b.CID, b.Reply, *b.On)
	})
}

func (s *Server) comment(w http.ResponseWriter, r *http.Request) {
	var b struct {
		VideoID string `json:"video_id"`
		Text    string `json:"text"`
	}
	if !decode(w, r, &b) {
		return
	}
	text := strings.TrimSpace(b.Text)
	if b.VideoID == "" || text == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "video_id and text required")
		return
	}
	if utf8.RuneCountInString(text) > maxCommentRunes {
		writeErr(w, http.StatusBadRequest, "bad_request", "评论内容过长（最多 500 字）")
		return
	}
	if s.checkDuplicateText("comment", b.VideoID, text) {
		writeErr(w, http.StatusConflict, "duplicate_content", "短时间内禁止对同一视频发送重复评论")
		return
	}
	s.write(w, r, func() (any, error) {
		c, err := s.Backend.PublishComment(b.VideoID, text)
		if err == nil {
			s.recordSentText("comment", b.VideoID, text)
		}
		return map[string]any{"id": c.ID, "text": c.Text}, err
	})
}

func (s *Server) loginOpen(w http.ResponseWriter, _ *http.Request) {
	if !s.tryAdminOp() {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "会话管理操作过于频繁，请稍后再试")
		return
	}
	if err := s.Backend.OpenLogin(); err != nil {
		writeErr(w, http.StatusBadGateway, "browser", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "hint": "扫码/验证请在串流桌面或浏览器里完成，随后调用 /v1/douyin/session/sync"})
}

func (s *Server) sessionSync(w http.ResponseWriter, _ *http.Request) {
	if !s.tryAdminOp() {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "会话管理操作过于频繁，请稍后再试")
		return
	}
	if err := s.Backend.SyncFromPage(); err != nil {
		writeErr(w, http.StatusBadGateway, "sync", err.Error())
		return
	}
	rep := s.Backend.IdentityReport()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"signedIn":          s.Backend.SignedIn(),
		"consistent":        rep.Consistent,
		"software_renderer": rep.SoftwareRenderer,
		"identity_issues":   rep.Issues,
	})
}

func (s *Server) identity(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.Backend.IdentityReport())
}

func (s *Server) collected(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.Collected()
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) collectFolders(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		fs, err := s.Backend.CollectFolders()
		return map[string]any{"items": fs}, err
	})
}

func (s *Server) createCollectFolder(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name   string `json:"name"`
		Public bool   `json:"public"`
	}
	if !decode(w, r, &b) {
		return
	}
	if strings.TrimSpace(b.Name) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "name required")
		return
	}
	s.write(w, r, func() (any, error) { return s.Backend.CreateCollectFolder(b.Name, b.Public) })
}

func (s *Server) moveToCollectFolder(w http.ResponseWriter, r *http.Request) {
	var b struct {
		VideoID    string   `json:"video_id"`
		FolderID   string   `json:"folder_id"`
		FolderName string   `json:"folder_name"`
		Selected   []string `json:"selected"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.VideoID == "" || b.FolderID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "video_id and folder_id required")
		return
	}
	s.write(w, r, func() (any, error) {
		return map[string]any{"ok": true}, s.Backend.PutInCollectFolder(b.VideoID, b.FolderID, b.FolderName, b.Selected)
	})
}

func (s *Server) mixes(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		ms, err := s.Backend.CollectedMixes()
		return map[string]any{"items": ms}, err
	})
}

func (s *Server) mixVideos(w http.ResponseWriter, r *http.Request) {
	mixID := r.URL.Query().Get("mix_id")
	if mixID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "mix_id required")
		return
	}
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.MixVideos(mixID)
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) watchLaterList(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.WatchLater()
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.History()
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) liked(w http.ResponseWriter, r *http.Request) {
	sec := r.URL.Query().Get("sec_uid")
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.Liked(sec)
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) posts(w http.ResponseWriter, r *http.Request) {
	sec := r.URL.Query().Get("sec_uid")
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.Posts(sec)
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) followFeed(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.FollowFeed()
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) friendFeed(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		vs, err := s.Backend.FriendFeed()
		return map[string]any{"items": summarizeAll(vs)}, err
	})
}

func (s *Server) notices(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		ns, err := s.Backend.Notices()
		return map[string]any{"items": ns}, err
	})
}

func (s *Server) unread(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		n, err := s.Backend.Unread()
		return map[string]any{"unread": n}, err
	})
}

func (s *Server) notInterested(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ID string `json:"id"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.ID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "id required")
		return
	}
	s.write(w, r, func() (any, error) { return map[string]any{"ok": true}, s.Backend.MarkNotInterested(b.ID) })
}

func (s *Server) recommend(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ID string `json:"id"`
		On *bool  `json:"on"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.ID == "" || b.On == nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "id and on required")
		return
	}
	s.write(w, r, func() (any, error) { return map[string]any{"ok": true}, s.Backend.SetRecommended(b.ID, *b.On) })
}

func (s *Server) imChats(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		cs, err := s.Backend.Chats()
		return map[string]any{"items": cs}, err
	})
}

func (s *Server) imSend(w http.ResponseWriter, r *http.Request) {
	if !s.AllowHighRiskIM {
		writeErr(w, http.StatusForbidden, "high_risk_disabled", "私信发送会向页面 webpack 注入模块，默认已关闭；如确需启用请设置 DS_ALLOW_HIGH_RISK_IM=true")
		return
	}
	var b struct {
		ChatID string `json:"chat_id"`
		Text   string `json:"text"`
	}
	if !decode(w, r, &b) {
		return
	}
	text := strings.TrimSpace(b.Text)
	if b.ChatID == "" || text == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "chat_id and text required")
		return
	}
	if utf8.RuneCountInString(text) > maxDMRunes {
		writeErr(w, http.StatusBadRequest, "bad_request", "私信内容过长（最多 1000 字）")
		return
	}
	if s.checkDuplicateText("dm", b.ChatID, text) {
		writeErr(w, http.StatusConflict, "duplicate_content", "短时间内禁止向同一会话发送重复私信")
		return
	}
	s.write(w, r, func() (any, error) {
		msg, err := s.Backend.SendDirectMessage(b.ChatID, text)
		if err == nil {
			s.recordSentText("dm", b.ChatID, text)
		}
		return msg, err
	})
}

func (s *Server) imShareFriends(w http.ResponseWriter, r *http.Request) {
	s.read(w, r, func() (any, error) {
		fs, err := s.Backend.ShareFriends()
		return map[string]any{"items": fs}, err
	})
}

func (s *Server) imShare(w http.ResponseWriter, r *http.Request) {
	if !s.AllowHighRiskIM {
		writeErr(w, http.StatusForbidden, "high_risk_disabled", "分享接口会 Hook 页面 fetch/XMLHttpRequest 原型，易触发风控，默认已关闭；如确需启用请设置 DS_ALLOW_HIGH_RISK_IM=true")
		return
	}
	var b struct {
		VideoID  string `json:"video_id"`
		TargetID string `json:"target_id"`
		Dry      bool   `json:"dry"`
	}
	if !decode(w, r, &b) {
		return
	}
	if b.VideoID == "" || b.TargetID == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "video_id and target_id required")
		return
	}
	s.write(w, r, func() (any, error) {
		return map[string]any{"ok": true}, s.Backend.ShareVideo(b.VideoID, b.TargetID, b.Dry)
	})
}

func (s *Server) guardRefresh(w http.ResponseWriter, _ *http.Request) {
	if !s.tryAdminOp() {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "会话管理操作过于频繁，请稍后再试")
		return
	}
	if err := s.Backend.RefreshGuard(); err != nil {
		writeErr(w, http.StatusBadGateway, "guard", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// LogRequests wraps the mux with simple request logging.
func LogRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}

// WithTimeout bounds a handler context.
func WithTimeout(h http.HandlerFunc, d time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()
		h(w, r.WithContext(ctx))
	}
}
