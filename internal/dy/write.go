package dy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/zninggo/douyin-selkies/internal/atomicfile"
)

// Writes (likes, saves, 稍后再看, bullet comments, shares) go through Web,
// a Douyin page of the app's own, logged in there by the user's scan: its
// scripts add what a write needs, the signature, the ticket guard's headers
// and x-tt-session-dtrait, which binds the session to the device it was
// made on. Never send a write from Go with the session's cookies: Douyin
// answers 用户未登录 and logs the session out everywhere (2026-11-16, a
// login was lost so). Nor touch the page's natives before a write: with
// Headers.prototype and XMLHttpRequest.prototype hooked to read what the
// SDK adds, the page's own fetch got 403 and the session died with it
// (2026-11-16 20:54, a second login lost).
type Web interface {
	// Eval runs js, the body of an async function, in the page once its
	// scripts are up, and returns the JSON of what it returns.
	Eval(ctx context.Context, js string) ([]byte, error)
	// Load goes to url, and lays the page out, hidden under the app, while
	// layout: what a script finds by its place needs it.
	Load(ctx context.Context, url string, layout bool) error
	// Cookies are the page's douyin.com cookies.
	Cookies() ([]Cookie, error)
}

// Cookie is a cookie as cookies.json keeps it.
type Cookie struct {
	Name     string `json:"name"`
	Value    string `json:"value"`
	Domain   string `json:"domain"`
	Path     string `json:"path"`
	Expires  int64  `json:"expires"`
	Secure   bool   `json:"secure"`
	HTTPOnly bool   `json:"httpOnly"`
	LocalWeb bool   `json:"localWeb,omitempty"` // session issued in Android's WebView
}

// LoggedIn tells whether cookies hold a login.
func LoggedIn(cs []Cookie) bool {
	for _, ck := range cs {
		if ck.Name == "sessionid" && ck.Value != "" {
			return true
		}
	}
	return false
}

// SetWeb gives the client the page its writes go through.
func (c *Client) SetWeb(w Web) { c.web = w }

// SaveCookies keeps cs as the client's login, in cookies.json too.
func (c *Client) SaveCookies(cs []Cookie) error {
	b, _ := json.Marshal(cs)
	c.cookieSaveMu.Lock()
	defer c.cookieSaveMu.Unlock()
	if bytes.Equal(b, c.savedCookies) && c.login.Load() != nil {
		return nil
	}
	file, err := c.cookieFilePath()
	if err != nil {
		return err
	}
	if err := writePrivate(file, b); err != nil {
		return err
	}
	c.savedCookies = b
	l := loginFromCookies(cs)
	c.login.Store(&l)
	c.needAnon.Store(false)
	c.generalVerifyUntil.Store(0)
	return nil
}

// Logout forgets the login, its cookies and ticket guard material; the
// client goes on anonymous.
func (c *Client) Logout() error {
	c.cookieSaveMu.Lock()
	c.savedCookies = nil
	c.cookieSaveMu.Unlock()
	for _, f := range []func() (string, error){c.cookieFilePath, c.guardFilePath} {
		if p, err := f(); err == nil {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	c.login.Store(nil)
	c.generalVerifyUntil.Store(0)
	if !c.loadCachedDevice() {
		c.needAnon.Store(true)
	}
	return nil
}

// writePrivate writes a file only the user reads, whole or not at all.
func writePrivate(path string, b []byte) error {
	return atomicfile.Write(path, b, 0o600)
}

// writeGate serializes page-backed requests while giving interactive user actions
// (like, collect, comment like, reply expansion) priority over background
// watch-history flushes so a batch never blocks a click.
var writeGate = func() *pageGate {
	g := &pageGate{}
	g.cond = sync.NewCond(&g.mu)
	return g
}()

type pageGate struct {
	mu          sync.Mutex
	cond        *sync.Cond
	busy        bool
	interactive int
}

func (g *pageGate) lock(interactive bool) {
	g.mu.Lock()
	if interactive {
		g.interactive++
		for g.busy {
			g.cond.Wait()
		}
		g.interactive--
	} else {
		for g.busy || g.interactive > 0 {
			g.cond.Wait()
		}
	}
	g.busy = true
	g.mu.Unlock()
}

func (g *pageGate) unlock() {
	g.mu.Lock()
	g.busy = false
	g.cond.Broadcast()
	g.mu.Unlock()
}

var (
	errNoWeb = errors.New("要先扫码登录抖音")
	// ErrNeedLogin is a write Douyin refused for want of a login.
	ErrNeedLogin = errors.New("抖音说没登录，请重新扫码登录")
	// ErrVerifyPassport is a write Douyin's gateway held for the account's
	// identity verification (短信 or 扫码): HTTP 200, an empty body, and
	// x-tt-verify-passport-decision with account_flow "verify" (#260).
	// Retrying from the hidden page only meets it again: the user has to
	// pass it in a page they see.
	ErrVerifyPassport = errors.New("抖音要求先完成身份验证（短信或扫码）")
)

// PassportError is ErrVerifyPassport with the write it held and Douyin's raw
// x-tt-verify-passport-decision header, which drives the passport verification
// UI on a visible Douyin page before Resend sends the write again.
type PassportError struct {
	Scene    string // the endpoint Douyin verifies for, as its decision names it
	Decision string // raw x-tt-verify-passport-decision JSON header
	c        *Client
	js       string
}

func (e *PassportError) Error() string        { return ErrVerifyPassport.Error() }
func (e *PassportError) Is(target error) bool { return target == ErrVerifyPassport }

// CanResend is false for IM. Its protobuf send must stay under user control.
func (e *PassportError) CanResend() bool { return e.c != nil && e.js != "" }

// Resend sends the held write once more from the page, as it is now, and
// returns Douyin's answer when it took it. It does not wait for writeGate:
// it runs while the verification panel holds the page, and Douyin's SDK
// may keep the fetch pending until the user is through, as long as ctx.
func (e *PassportError) Resend(ctx context.Context) ([]byte, error) {
	if !e.CanResend() || e.c.web == nil {
		return nil, errNoWeb
	}
	b, err := e.c.web.Eval(ctx, e.js)
	if err != nil {
		return nil, err
	}
	r, err := parseWriteReply(b)
	if err != nil {
		return nil, err
	}
	text, err := r.outcome()
	switch pe, _ := err.(*PassportError); {
	case err == nil:
		e.c.syncCookies()
	case pe != nil:
		pe.c, pe.js = e.c, e.js
	case err == errRetry:
		err = fmt.Errorf("抖音没接受（HTTP %d）：%.200s", r.HTTP, r.Text)
	}
	return text, err
}

// writeReply is what the page reports of a write's answer: only the
// reply's own status_code counts, it may nest others, as
// user_collect_count's.
type writeReply struct {
	HTTP     int
	Code     *int
	Text     string
	Passport string // x-tt-verify-passport-decision, when Douyin sent one
}

func parseWriteReply(b []byte) (writeReply, error) {
	var r writeReply
	err := json.Unmarshal(b, &r)
	return r, err
}

// outcome is the reply's text when Douyin took the write, or why not;
// errRetry for an answer worth trying again.
func (r writeReply) outcome() ([]byte, error) {
	switch {
	case r.HTTP == 200 && r.Code != nil && *r.Code == 0:
		return []byte(r.Text), nil
	case r.Code != nil && *r.Code == 8:
		return nil, ErrNeedLogin
	}
	if pe := passportDecision(r.Passport); pe != nil {
		return nil, pe
	}
	return nil, errRetry
}

func passportDecision(raw string) *PassportError {
	var d struct {
		Flow  string `json:"account_flow"`
		Event struct {
			Scene string `json:"verify_scene"`
		} `json:"event_params"`
	}
	if raw != "" && json.Unmarshal([]byte(raw), &d) == nil && d.Flow == "verify" {
		return &PassportError{Scene: d.Event.Scene, Decision: raw}
	}
	return nil
}

var errRetry = errors.New("retry")

const (
	form           = "application/x-www-form-urlencoded; charset=UTF-8"
	writeHost      = "https://www-hj.douyin.com"
	followEndpoint = "https://www.douyin.com/aweme/v1/web/commit/follow/user/"
)

// write sends a form to a write endpoint.
func (c *Client) write(path, body string) error {
	return c.post(path, "", body, form)
}

// post sends a POST to a write endpoint, with query and a body of type,
// from the page, and saves the cookies it leaves renewed.
func (c *Client) post(path, query, body, typ string) error {
	return c.send(path, query, body, typ, 3)
}

// send is post, tried up to tries times, with interactive priority and cookie sync.
func (c *Client) send(path, query, body, typ string, tries int) error {
	return c.sendOpt(path, query, body, typ, tries, true, true)
}

func (c *Client) sendOpt(path, query, body, typ string, tries int, interactive, syncCookie bool) error {
	_, err := c.sendResult(writeHost+path, query, body, typ, tries, interactive, syncCookie)
	return err
}

// Page load can precede signing readiness. Full pages may not expose getStatus.
const waitForSigningJS = `
const signingReady = await (async () => {
  for (let i = 0; ; i++) {
    const sdk = window.ucSecureConsumerSDK;
    const status = sdk && typeof sdk.getStatus === "function" && sdk.getStatus();
    if (document.readyState === "complete" && window.bdms && (!status || status.state === "ready")) return true;
    if (i === 20) return false;
    await new Promise(resolve => setTimeout(resolve, 100));
  }
})();
`

func (c *Client) sendResult(endpoint, query, body, typ string, tries int, interactive, syncCookie bool) ([]byte, error) {
	writeGate.lock(interactive)
	defer writeGate.unlock()
	if c.web == nil {
		return nil, errNoWeb
	}
	params, err := url.ParseQuery(query)
	if err != nil {
		return nil, err
	}
	base := "aid=6383&channel=channel_pc_web&pc_client_type=1&version_code=170400&version_name=17.4.0"
	if !params.Has("device_platform") {
		base = "device_platform=webapp&" + base
	}
	u := endpoint + "?" + base
	if query != "" {
		u += "&" + query
	}
	args, _ := json.Marshal([]string{u, typ, body})
	// Douyin exposes x-tt-verify-passport-decision to the page across
	// origins (#260's log read it so).
	js := "const [u, type, body] = " + string(args) + ";\n"
	if interactive {
		js += waitForSigningJS + `if (!signingReady) throw new Error("抖音网页签名尚未就绪，请稍后重试");
`
	}
	js += `const r = await fetch(u, { method: "POST", credentials: "include", headers: { "content-type": type }, body });
const t = await r.text();
let code = null;
try { code = JSON.parse(t).status_code; } catch {}
return { http: r.status, code, text: code === 0 ? t : t.slice(0, 300), passport: r.headers.get("x-tt-verify-passport-decision") || "" };`
	var r writeReply
	for try := range tries {
		if try > 0 {
			time.Sleep(time.Second) // a page just loaded may sign only once its scripts settle
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		var b []byte
		b, err = c.web.Eval(ctx, js)
		cancel()
		if err == nil {
			r, err = parseWriteReply(b)
		}
		if err != nil {
			continue
		}
		text, out := r.outcome()
		switch pe, _ := out.(*PassportError); {
		case out == nil:
			if syncCookie {
				c.syncCookies()
			}
			return text, nil
		case pe != nil:
			pe.c, pe.js = c, js
			return nil, pe
		case out != errRetry:
			return nil, out
		}
	}
	if err != nil {
		return nil, err
	}
	if endpoint == followEndpoint && r.HTTP == 403 && r.Text == "" {
		return nil, errors.New("抖音拒绝了关注操作（HTTP 403），请在抖音网页确认登录和验证状态后重试")
	}
	return nil, fmt.Errorf("抖音没接受（HTTP %d）：%.200s", r.HTTP, r.Text)
}

// pageGet reads path with query from the page, whose scripts sign it as
// theirs: a read Douyin holds back from the client for its verification
// (ErrVerify) it gives the page once the page has passed it (2026-11-19,
// replies: passed in the page, the client's next ask was held back again).
// Because pageGet runs in the hidden WebView, verifyCenter can intercept fetch
// and mount an invisible captcha modal that holds fetch pending; polling for
// captcha DOM changes and bounding the wait returns ErrVerify promptly instead
// of stalling writeGate for 30s. Douyin's pages always hold a hidden
// iframe#nocaptcha-container (src …/rc-verifycenter/rmc-nocaptcha/…), which is
// no captcha: only the captcha's own iframe (…/verifycenter/captcha/v2) or its
// frameless wrapper counts (2026-11-24, measured on www.douyin.com and signPage).
func (c *Client) pageGet(path, query string) ([]byte, error) {
	writeGate.lock(true)
	defer writeGate.unlock()
	if c.web == nil {
		return nil, ErrVerify
	}
	args, _ := json.Marshal("https://www.douyin.com" + pagePath(path, query))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b, err := c.web.Eval(ctx, "const url = "+string(args)+`;
const capEl = document.getElementById("captcha_container");
const capBefore = capEl ? capEl.childElementCount : 0;
const bodyBefore = document.body ? document.body.childElementCount : 0;
const hasCaptcha = () => {
  if (capEl && capEl.childElementCount > capBefore) return true;
  if (window.__mdSignPage && document.body && document.body.childElementCount > bodyBefore) {
    for (let i = bodyBefore; i < document.body.children.length; i++) {
      const tag = document.body.children[i].tagName;
      if (tag !== "SCRIPT" && tag !== "STYLE" && tag !== "LINK") return true;
    }
  }
  if (document.querySelector(".captcha_verify_container, .vc-captcha-verify-container, #secsdk-captcha-drag-wrapper, iframe[src*='/verifycenter/captcha/'], #vc_captcha_wrapper")) return true;
  return [...document.querySelectorAll("#uc-second-verify *, .second-verify-mask, [class*='second_verify_mask'], [class*='face_auth_mask'], .vc-second-valid-container, .vc-second-valid-mask")].some(el => {
    const r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0 && getComputedStyle(el).visibility === "visible";
  });
};
return await new Promise((resolve, reject) => {
  let done = false;
  const finish = (v) => {
    if (done) return;
    done = true;
    clearInterval(iv);
    clearTimeout(to);
    resolve(v);
  };
  const iv = setInterval(() => {
    if (hasCaptcha()) finish({ http: 200, text: "", verify: true });
  }, 200);
  const to = setTimeout(() => finish({ http: 200, text: "", verify: true }), 10000);
  fetch(url, { credentials: "include" }).then(async (r) => {
    const text = await r.text();
    finish({ http: r.status, text });
  }).catch((e) => {
    if (!done) {
      done = true;
      clearInterval(iv);
      clearTimeout(to);
      reject(e);
    }
  });
});`)
	if err != nil {
		return nil, err
	}
	var r struct {
		HTTP   int
		Text   string
		Verify bool
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	switch {
	case r.Verify:
		return nil, ErrVerify // hidden page mounted or stalled on verification captcha
	case r.HTTP == 403 && path == videoDetailPath:
		return nil, &VideoForbiddenError{SignedIn: hasLoggedInOrTicketGuardCookie(c.cookies().cookie)}
	case r.HTTP != 200:
		return nil, fmt.Errorf("dy: %s HTTP %d", path, r.HTTP)
	case r.Text == "":
		return nil, ErrVerify // the page is held back too: it has to pass first
	}
	c.syncCookies()
	return []byte(r.Text), nil
}

// pagePath is path with query as the page asks it.
func pagePath(path, query string) string {
	return path + "?device_platform=webapp&aid=6383&channel=channel_pc_web&" + query
}

// SyncCookies saves the page's current douyin.com cookies when they hold a login.
func (c *Client) SyncCookies() {
	if c.web != nil {
		c.syncCookies()
	}
}

// syncCookies saves the page's cookies, which it renews as it goes, while
// they hold the login.
func (c *Client) syncCookies() {
	if cs, err := c.web.Cookies(); err == nil && LoggedIn(cs) {
		c.SaveCookies(cs)
	}
}

// RefreshGuard saves the ticket guard's material (guard.go), which the page
// keeps in its localStorage.
func (c *Client) RefreshGuard() error {
	writeGate.lock(true)
	defer writeGate.unlock()
	if c.web == nil {
		return errNoWeb
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	b, err := c.web.Eval(ctx, `const j = (k) => JSON.parse(localStorage.getItem(k) || "null");
const cr = j("security-sdk/s_sdk_crypt_sdk"), s = j("security-sdk/s_sdk_sign_data_key/web_protect"), v = j("security-sdk/s_sdk_server_cert_key");
if (!cr || !s || !v) return null;
const cd = JSON.parse(cr.data), sd = JSON.parse(s.data);
return { ticket: sd.ticket, ts_sign: sd.ts_sign, private_key: cd.ec_privateKey, server_cert: v.cert };`)
	if err != nil {
		return err
	}
	var g guard
	if err := json.Unmarshal(b, &g); err != nil || g.Ticket == "" || g.PrivateKey == "" || g.ServerCert == "" {
		return errors.New("抖音页面里没有签名素材，可能没登录")
	}
	file, err := c.guardFilePath()
	if err != nil {
		return err
	}
	return writePrivate(file, b)
}

// SetLiked likes the video with the given ID, or takes the like back.
func (c *Client) SetLiked(id string, on bool) error {
	return c.write("/aweme/v1/web/commit/item/digg/", fmt.Sprintf("aweme_id=%s&item_type=0&type=%d", id, b2i(on)))
}

func (c *Client) MarkNotInterested(id string) error {
	item := url.Values{"aweme_id": {id}}.Encode()
	return c.sendOpt("/aweme/v1/web/commit/dislike/item/", item, item, form, 1, true, true)
}

func (c *Client) SetRecommended(id string, on bool) error {
	path := "/aweme/v1/web/familiar/recommend/cancel"
	body := url.Values{"item_id": {id}, "type": {"2"}, "source": {"0"}}
	if on {
		path = "/aweme/v1/web/familiar/recommend/submit"
		body.Set("is_friend_recommend", "0")
	}
	return c.post(path, "app_name=douyin_web&device_platform=", body.Encode(), form)
}

// SetSaved saves the item with the given ID (收藏), or takes it out;
// awemeType is its Video.AwemeType, 68 for a 图文 post.
func (c *Client) SetSaved(id string, awemeType int, on bool) error {
	return c.write("/aweme/v1/web/aweme/collect/", fmt.Sprintf("action=%d&aweme_id=%s&aweme_type=%d", b2i(on), id, awemeType))
}

// SetFollowed follows or unfollows a user (type 1 follows, 0 unfollows) through
// the logged-in WebView page and returns the resulting follow_status (0, 1, or 2).
func (c *Client) SetFollowed(uid, _ string, on bool) (int, error) {
	if uid == "" {
		return 0, errors.New("缺少作者 UID")
	}
	body := url.Values{"user_id": {uid}, "type": {strconv.Itoa(b2i(on))}}
	b, err := c.sendResult(followEndpoint, "", body.Encode(), form, 3, true, true)
	if err != nil {
		return 0, err
	}
	return FollowStatus(b, on)
}

// FollowStatus is the follow_status Douyin's answer to commit/follow/user
// gives, checked against on, what was asked.
func FollowStatus(b []byte, on bool) (int, error) {
	var r struct {
		Follow *int `json:"follow_status"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return 0, err
	}
	if r.Follow == nil || *r.Follow < 0 || *r.Follow > 2 {
		return 0, errors.New("抖音未返回有效的关注状态")
	}
	if (*r.Follow != 0) != on {
		return 0, errors.New("抖音未更新关注状态")
	}
	return *r.Follow, nil
}

// SetCommentLiked likes a comment (cid) of the video with the given ID, or
// takes the like back, as the page's heart does: digg_type 1 likes, 2 takes
// back; level 1 is a comment, 3 a reply (read from Douyin's page, 2026-11-16).
func (c *Client) SetCommentLiked(videoID, cid string, reply, on bool) error {
	digg, level := "2", "1"
	if on {
		digg = "1"
	}
	if reply {
		level = "3"
	}
	q := url.Values{"cid": {cid}, "aweme_id": {videoID}, "digg_type": {digg}, "channel_id": {"0"}, "app_name": {"aweme"},
		"item_type": {"0"}, "level": {level}, "enter_from": {"video_detail"}, "previous_page": {"video_detail"}}
	return c.post("/aweme/v1/web/comment/digg", q.Encode(), "", form)
}

// Watched tells Douyin the user watched the video with the given ID, as its
// page does as one plays: into 观看历史, and a play counted. Without it the
// recommend feed brings back what was watched here (2026-11-19).
// authorUID is the author's numeric ID (Video.AuthorUID), awemeType its
// Video.AwemeType.
func (c *Client) Watched(id, authorUID string, awemeType int) error {
	q := url.Values{"author_id": {authorUID}, "aweme_id": {id}}
	if err := c.sendOpt("/aweme/v1/web/history/write/", "", q.Encode(), form, 3, false, false); err != nil {
		return err
	}
	// Best effort, once: Douyin answers most videos' play with nothing, its
	// own page's too (2026-11-19, 3 of 4 from www.douyin.com, fetch and XHR).
	q = url.Values{"aweme_type": {strconv.Itoa(awemeType)}, "item_id": {id}, "play_delta": {"1"}, "source": {"0"}}
	c.sendOpt("/aweme/v2/web/aweme/stats/", "", q.Encode(), form, 1, false, false)
	return nil
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// SetWatchLater puts the video with the given ID in 稍后再看, or takes it out.
func (c *Client) SetWatchLater(id string, on bool) error {
	if on {
		body, _ := json.Marshal(map[string]any{"item_to_playinfo": map[string]any{id: map[string]int{"play_duration": 0, "loop_status": 0}}, "action_type": 1})
		return c.post("/aweme/v1/web/watchlater/upsert/", "", string(body), "application/json")
	}
	body, _ := json.Marshal(map[string]any{"remove_item_ids": []string{id}, "remove_type": 0})
	return c.post("/aweme/v1/web/watchlater/remove/", "", string(body), "application/json")
}

// SendDanmaku posts a bullet comment on the video with the given ID, at
// where it plays; everyone watching it sees it. uid is the user's own
// numeric ID (User.UID).
func (c *Client) SendDanmaku(id, uid string, at time.Duration, text string) error {
	q := url.Values{"item_id": {id}, "offset_time": {fmt.Sprint(at.Milliseconds())}, "text": {text}, "user_id": {uid},
		"enter_from": {"video_detail"}, "previous_page": {"video_detail"}}
	return c.post("/aweme/v1/web/danmaku/post_v2/", q.Encode(), "", form)
}

// Sharee is one the share panel offers: an account, or a group chat the
// user is in.
type Sharee struct {
	ID           string // the account's sec_uid, or the group's conversation short ID
	UID          string // the account's numeric user_id, empty for groups
	Name, Avatar string // Name is the user's remark for the account, else its nickname
	Nickname     string // the account's own name, which @mentions use; empty for groups
	Group        bool
}
