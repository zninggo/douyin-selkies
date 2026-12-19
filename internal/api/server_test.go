package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zninggo/douyin-selkies/internal/dy"
	"github.com/zninggo/douyin-selkies/internal/gate"
)

type fakeBackend struct {
	writes    int
	lastOn    bool
	risk      bool
	signedOut bool
}

func (f *fakeBackend) SignedIn() bool { return !f.signedOut }
func (f *fakeBackend) Feed() ([]dy.Video, error) {
	return []dy.Video{{ID: "1", Desc: "d", Author: "a", Likes: 3}}, nil
}
func (f *fakeBackend) Video(id string) (dy.Video, error)   { return dy.Video{ID: id}, nil }
func (f *fakeBackend) Profile(sec string) (dy.User, error) { return dy.User{ID: sec}, nil }
func (f *fakeBackend) Self() (dy.User, error)              { return dy.User{ID: "me"}, nil }
func (f *fakeBackend) Comments(id string) ([]dy.Comment, error) {
	return []dy.Comment{{ID: "c1", Text: "hi"}}, nil
}
func (f *fakeBackend) SetLiked(id string, on bool) error {
	f.writes++
	f.lastOn = on
	if f.risk {
		return &riskErr{}
	}
	return nil
}
func (f *fakeBackend) SetSaved(id string, t int, on bool) error      { f.writes++; return nil }
func (f *fakeBackend) SetFollowed(uid string, on bool) (int, error)  { f.writes++; return 1, nil }
func (f *fakeBackend) SetWatchLater(id string, on bool) error        { f.writes++; return nil }
func (f *fakeBackend) SetCommentLiked(v, c string, r, on bool) error { f.writes++; return nil }
func (f *fakeBackend) PublishComment(v, t string) (dy.Comment, error) {
	f.writes++
	return dy.Comment{ID: "c"}, nil
}
func (f *fakeBackend) SyncFromPage() error { return nil }
func (f *fakeBackend) OpenLogin() error    { return nil }
func (f *fakeBackend) RefreshGuard() error { return nil }
func (f *fakeBackend) IdentityReport() dy.IdentityReport {
	return dy.IdentityReport{
		Identity:         dy.DeviceIdentity{UA: "test-ua", Platform: "Linux x86_64", Source: "page"},
		SoftwareRenderer: true,
		Consistent:       true,
		Issues:           []dy.IdentityIssue{{Severity: "warn", Field: "webgl_renderer", Message: "software renderer"}},
	}
}
func (f *fakeBackend) Collected() ([]dy.Video, error) {
	return []dy.Video{{ID: "col1", Desc: "collected"}}, nil
}
func (f *fakeBackend) CollectFolders() ([]dy.CollectFolder, error) {
	return []dy.CollectFolder{{ID: "f1", Name: "default"}}, nil
}
func (f *fakeBackend) CreateCollectFolder(name string, public bool) (dy.CollectFolder, error) {
	f.writes++
	return dy.CollectFolder{ID: "f2", Name: name}, nil
}
func (f *fakeBackend) PutInCollectFolder(videoID, folderID, folderName string, selected []string) error {
	f.writes++
	return nil
}
func (f *fakeBackend) CollectedMixes() ([]dy.CollectedMix, error) {
	return []dy.CollectedMix{{Mix: dy.Mix{ID: "m1", Name: "playlist"}}}, nil
}
func (f *fakeBackend) MixVideos(mixID string) ([]dy.Video, error) {
	return []dy.Video{{ID: "mv1", Desc: mixID}}, nil
}
func (f *fakeBackend) WatchLater() ([]dy.Video, error)      { return []dy.Video{{ID: "wl1"}}, nil }
func (f *fakeBackend) History() ([]dy.Video, error)         { return []dy.Video{{ID: "h1"}}, nil }
func (f *fakeBackend) Liked(sec string) ([]dy.Video, error) { return []dy.Video{{ID: "l1"}}, nil }
func (f *fakeBackend) Posts(sec string) ([]dy.Video, error) { return []dy.Video{{ID: "p1"}}, nil }
func (f *fakeBackend) FollowFeed() ([]dy.Video, error)      { return []dy.Video{{ID: "ff1"}}, nil }
func (f *fakeBackend) FriendFeed() ([]dy.Video, error)      { return []dy.Video{{ID: "fr1"}}, nil }
func (f *fakeBackend) Notices() ([]dy.Notice, error)        { return []dy.Notice{{ID: "n1"}}, nil }
func (f *fakeBackend) Unread() (int, error)                 { return 3, nil }
func (f *fakeBackend) MarkNotInterested(id string) error    { f.writes++; return nil }
func (f *fakeBackend) SetRecommended(id string, on bool) error {
	f.writes++
	return nil
}
func (f *fakeBackend) Chats() ([]dy.Chat, error) {
	return []dy.Chat{{ID: "c1", ShortID: 123}}, nil
}
func (f *fakeBackend) SendDirectMessage(chatID, text string) (dy.Message, error) {
	f.writes++
	return dy.Message{Mine: true, Text: text}, nil
}
func (f *fakeBackend) ShareFriends() ([]dy.Sharee, error) {
	return []dy.Sharee{{ID: "u1", Name: "alice"}}, nil
}
func (f *fakeBackend) ShareVideo(videoID, targetID string, dry bool) error {
	f.writes++
	return nil
}

type riskErr struct{}

func (*riskErr) Error() string { return "抖音要求先完成验证" }

func newTestServer(fb *fakeBackend) *Server {
	lim := gate.DefaultLimits()
	lim.WriteMinInterval = time.Millisecond
	lim.WriteJitter = 0
	lim.ReadMinInterval = 0
	lim.ReadJitter = 0
	lim.BreakerCooldown = time.Minute
	return &Server{Backend: fb, Gate: gate.New(lim)}
}

func do(t *testing.T, s *Server, method, path, body string, token string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec
}

func TestFeedAndLike(t *testing.T) {
	fb := &fakeBackend{}
	s := newTestServer(fb)
	s.Token = "secret"
	if rec := do(t, s, "GET", "/v1/douyin/feed", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: want 401, got %d", rec.Code)
	}
	rec := do(t, s, "GET", "/v1/douyin/feed", "", "secret")
	if rec.Code != 200 {
		t.Fatalf("feed: %d %s", rec.Code, rec.Body.String())
	}
	var out struct{ Items []videoSummary }
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Items) != 1 || out.Items[0].ID != "1" {
		t.Fatalf("feed items: %+v", out.Items)
	}
	if rec := do(t, s, "POST", "/v1/douyin/like", `{"id":"1"}`, "secret"); rec.Code != 400 {
		t.Fatalf("missing on: want 400, got %d", rec.Code)
	}
	rec = do(t, s, "POST", "/v1/douyin/like", `{"id":"1","on":true}`, "secret")
	if rec.Code != 200 || fb.writes != 1 || !fb.lastOn {
		t.Fatalf("like: code=%d writes=%d lastOn=%v body=%s", rec.Code, fb.writes, fb.lastOn, rec.Body.String())
	}
}

func TestRiskTripsBreaker(t *testing.T) {
	fb := &fakeBackend{risk: true}
	s := newTestServer(fb)
	rec := do(t, s, "POST", "/v1/douyin/like", `{"id":"1","on":true}`, "")
	if rec.Code != 502 {
		t.Fatalf("risk write: want 502, got %d %s", rec.Code, rec.Body.String())
	}
	// breaker now open: a second write is refused without reaching the backend
	rec = do(t, s, "POST", "/v1/douyin/like", `{"id":"1","on":true}`, "")
	if rec.Code != 503 {
		t.Fatalf("after trip: want 503, got %d %s", rec.Code, rec.Body.String())
	}
	if fb.writes != 1 {
		t.Fatalf("backend called %d times, want 1", fb.writes)
	}
	// reads are also blocked while the breaker is open to avoid escalating risk
	if rec := do(t, s, "GET", "/v1/douyin/feed", "", ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("read with open breaker: want 503, got %d %s", rec.Code, rec.Body.String())
	}
	// resetting the breaker restores reads
	if rec := do(t, s, "POST", "/v1/gate/reset", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("gate reset: %d", rec.Code)
	}
	if rec := do(t, s, "GET", "/v1/douyin/feed", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("read after reset: %d", rec.Code)
	}
}

func TestIdentityAndSessionSync(t *testing.T) {
	fb := &fakeBackend{}
	s := newTestServer(fb)
	s.Token = "secret"
	if rec := do(t, s, "GET", "/v1/douyin/identity", "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("identity no token: want 401, got %d", rec.Code)
	}
	rec := do(t, s, "GET", "/v1/douyin/identity", "", "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("identity: %d %s", rec.Code, rec.Body.String())
	}
	var rep dy.IdentityReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode identity: %v", err)
	}
	if !rep.Consistent || !rep.SoftwareRenderer || rep.Identity.Platform != "Linux x86_64" {
		t.Fatalf("unexpected identity report: %+v", rep)
	}
	rec = do(t, s, "POST", "/v1/douyin/session/sync", "", "secret")
	if rec.Code != http.StatusOK {
		t.Fatalf("session sync: %d %s", rec.Code, rec.Body.String())
	}
	var syncOut map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &syncOut); err != nil {
		t.Fatalf("decode sync: %v", err)
	}
	if syncOut["ok"] != true || syncOut["software_renderer"] != true {
		t.Fatalf("unexpected sync payload: %+v", syncOut)
	}
}

func TestPersonalListsAndIM(t *testing.T) {
	fb := &fakeBackend{}
	lim := gate.DefaultLimits()
	lim.WriteMinInterval = time.Millisecond
	lim.WriteJitter = 0
	lim.WritePerHour = 20
	lim.ReadMinInterval = 0
	lim.ReadJitter = 0
	lim.ReadPerMinute = 100
	s := &Server{Backend: fb, Gate: gate.New(lim), Token: "secret", AllowHighRiskIM: true}

	for _, path := range []string{
		"/v1/douyin/collected",
		"/v1/douyin/collect-folders",
		"/v1/douyin/mixes",
		"/v1/douyin/mix/videos?mix_id=m1",
		"/v1/douyin/watch-later",
		"/v1/douyin/history",
		"/v1/douyin/liked",
		"/v1/douyin/posts",
		"/v1/douyin/follow-feed",
		"/v1/douyin/friend-feed",
		"/v1/douyin/notices",
		"/v1/douyin/unread",
		"/v1/douyin/im/chats",
		"/v1/douyin/im/share-friends",
	} {
		rec := do(t, s, "GET", path, "", "secret")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: want 200, got %d %s", path, rec.Code, rec.Body.String())
		}
	}

	if rec := do(t, s, "GET", "/v1/douyin/mix/videos", "", "secret"); rec.Code != http.StatusBadRequest {
		t.Fatalf("mix videos missing mix_id: want 400, got %d", rec.Code)
	}

	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/douyin/collect-folders", `{"name":"saved","public":false}`},
		{"/v1/douyin/collect-folders/move", `{"video_id":"v1","folder_id":"f1","folder_name":"saved","selected":["f1"]}`},
		{"/v1/douyin/not-interested", `{"id":"v1"}`},
		{"/v1/douyin/recommend", `{"id":"v1","on":true}`},
		{"/v1/douyin/im/send", `{"chat_id":"c1","text":"hi"}`},
		{"/v1/douyin/im/share", `{"video_id":"v1","target_id":"u1","dry":true}`},
	} {
		rec := do(t, s, "POST", tc.path, tc.body, "secret")
		if rec.Code != http.StatusOK {
			t.Fatalf("POST %s: want 200, got %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
	if fb.writes != 6 {
		t.Fatalf("expected 6 writes, got %d", fb.writes)
	}
}

func TestHighRiskIMDisabledByDefault(t *testing.T) {
	fb := &fakeBackend{}
	s := newTestServer(fb)
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/v1/douyin/im/send", `{"chat_id":"c1","text":"hi"}`},
		{"/v1/douyin/im/share", `{"video_id":"v1","target_id":"u1","dry":true}`},
	} {
		rec := do(t, s, "POST", tc.path, tc.body, "")
		if rec.Code != http.StatusForbidden {
			t.Fatalf("POST %s default: want 403, got %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}
	if fb.writes != 0 {
		t.Fatalf("expected 0 writes when high-risk IM disabled, got %d", fb.writes)
	}
}

func TestWriteRequiresSignedIn(t *testing.T) {
	fb := &fakeBackend{signedOut: true}
	s := newTestServer(fb)
	rec := do(t, s, "POST", "/v1/douyin/like", `{"id":"1","on":true}`, "")
	if rec.Code != http.StatusUnauthorized || fb.writes != 0 {
		t.Fatalf("want 401 and 0 writes when signed out, got code=%d writes=%d body=%s", rec.Code, fb.writes, rec.Body.String())
	}
}

func TestCommentLengthAndDedupe(t *testing.T) {
	fb := &fakeBackend{}
	s := newTestServer(fb)
	tooLong := strings.Repeat("评", maxCommentRunes+1)
	if rec := do(t, s, "POST", "/v1/douyin/comment", `{"video_id":"v1","text":"`+tooLong+`"}`, ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("too long comment: want 400, got %d", rec.Code)
	}
	if rec := do(t, s, "POST", "/v1/douyin/comment", `{"video_id":"v1","text":"不错"}`, ""); rec.Code != http.StatusOK {
		t.Fatalf("first comment: want 200, got %d %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, s, "POST", "/v1/douyin/comment", `{"video_id":"v1","text":"不错"}`, ""); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate comment: want 409, got %d %s", rec.Code, rec.Body.String())
	}
	if fb.writes != 1 {
		t.Fatalf("expected 1 write after dedupe, got %d", fb.writes)
	}
}

func TestAdminOpsRateLimited(t *testing.T) {
	fb := &fakeBackend{}
	s := newTestServer(fb)
	if rec := do(t, s, "POST", "/v1/douyin/guard/refresh", "", ""); rec.Code != http.StatusOK {
		t.Fatalf("first guard refresh: want 200, got %d", rec.Code)
	}
	if rec := do(t, s, "POST", "/v1/douyin/guard/refresh", "", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("rapid second guard refresh: want 429, got %d", rec.Code)
	}
}
