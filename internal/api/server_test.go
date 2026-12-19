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
	writes int
	lastOn bool
	risk   bool
}

func (f *fakeBackend) SignedIn() bool { return true }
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

type riskErr struct{}

func (*riskErr) Error() string { return "抖音要求先完成验证" }

func newTestServer(fb *fakeBackend) *Server {
	lim := gate.DefaultLimits()
	lim.WriteMinInterval = time.Millisecond
	lim.WriteJitter = 0
	lim.ReadMinInterval = 0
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
	// reads still work while the breaker is open
	if rec := do(t, s, "GET", "/v1/douyin/feed", "", ""); rec.Code != 200 {
		t.Fatalf("read with open breaker: %d", rec.Code)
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
