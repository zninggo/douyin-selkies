// Package adapter binds the ported dy package to the api.Backend surface.
package adapter

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/zninggo/douyin-selkies/internal/browser"
	"github.com/zninggo/douyin-selkies/internal/dy"
)

// Adapter wraps a dy.Client plus its browser-backed Web page.
type Adapter struct {
	C         *dy.Client
	Web       *browser.Web
	configDir string
}

// New opens the client's config dir and attaches the browser page.
func New(configDir string, web *browser.Web) (*Adapter, error) {
	c, err := dy.NewAt(configDir, &http.Transport{Proxy: http.ProxyFromEnvironment})
	if err != nil {
		return nil, err
	}
	if web != nil {
		c.SetWeb(web)
		applyIdentity(c, configDir, web)
	}
	return &Adapter{C: c, Web: web, configDir: configDir}, nil
}

// applyIdentity loads any persisted browser identity immediately so the API
// starts without blocking on Chrome/bdms readiness, then refreshes from the
// live page in the background until it succeeds.
func applyIdentity(c *dy.Client, configDir string, web *browser.Web) {
	if id, err := loadIdentity(configDir); err == nil {
		c.SetDeviceIdentity(id)
	}
	go func() {
		for i := 0; i < 10; i++ {
			if refreshIdentity(c, configDir, web) {
				logIdentityReport(c.IdentityReport())
				return
			}
			time.Sleep(3 * time.Second)
		}
		logIdentityReport(c.IdentityReport())
	}()
}

func refreshIdentity(c *dy.Client, configDir string, web *browser.Web) bool {
	if web == nil {
		return false
	}
	ctx, cancel := contextWithTimeout()
	defer cancel()
	id, err := web.Identity(ctx)
	if err != nil {
		log.Printf("[identity] warn: failed to read live browser identity: %v", err)
		return false
	}
	c.SetDeviceIdentity(id)
	if err := saveIdentity(configDir, c.DeviceIdentity()); err != nil {
		log.Printf("[identity] warn: failed to persist browser identity: %v", err)
	}
	return true
}

func logIdentityReport(r dy.IdentityReport) {
	for _, it := range r.Issues {
		log.Printf("[identity] %s (%s): %s", it.Severity, it.Field, it.Message)
	}
}

func (a *Adapter) SignedIn() bool { return a.C.SignedIn() }

func (a *Adapter) Feed() ([]dy.Video, error) { return a.C.Feed() }

func (a *Adapter) Video(id string) (dy.Video, error) { return a.C.Video(id) }

func (a *Adapter) Profile(secUID string) (dy.User, error) { return a.C.Profile(secUID) }

func (a *Adapter) Self() (dy.User, error) { return a.C.Self() }

// Comments fetches the first page only: callers want a snapshot, not an
// unbounded crawl, and every extra page costs another request against the gate.
func (a *Adapter) Comments(videoID string) ([]dy.Comment, error) {
	page := a.C.Comments(videoID)
	cs, err := page()
	if err != nil {
		return nil, err
	}
	if cs == nil {
		return []dy.Comment{}, nil
	}
	return cs, nil
}

func (a *Adapter) SetLiked(id string, on bool) error { return a.C.SetLiked(id, on) }

func (a *Adapter) SetSaved(id string, awemeType int, on bool) error {
	return a.C.SetSaved(id, awemeType, on)
}

func (a *Adapter) SetFollowed(uid string, on bool) (int, error) { return a.C.SetFollowed(uid, "", on) }

func (a *Adapter) SetWatchLater(id string, on bool) error { return a.C.SetWatchLater(id, on) }

func (a *Adapter) SetCommentLiked(videoID, cid string, reply, on bool) error {
	return a.C.SetCommentLiked(videoID, cid, reply, on)
}

func (a *Adapter) PublishComment(videoID, text string) (dy.Comment, error) {
	return a.C.PublishComment(dy.PublishCommentReq{VideoID: videoID, Text: text})
}

// SyncFromPage pulls the logged-in cookies from the page's session and saves
// them beside the client's config, so the next start resumes the same login.
func (a *Adapter) SyncFromPage() error {
	if a.Web == nil {
		return errors.New("browser page not configured")
	}
	cs, err := a.Web.Cookies()
	if err != nil {
		return err
	}
	if !dy.LoggedIn(cs) {
		return errors.New("页面里没有登录态（未找到 sessionid）")
	}
	if err := a.C.SaveCookies(cs); err != nil {
		return err
	}
	if err := a.C.ReloadCookies(); err != nil {
		return err
	}
	refreshIdentity(a.C, a.configDir, a.Web)
	logIdentityReport(a.C.IdentityReport())
	return nil
}

func (a *Adapter) IdentityReport() dy.IdentityReport { return a.C.IdentityReport() }

// OpenLogin loads the login page in the browser page.
func (a *Adapter) OpenLogin() error {
	if a.Web == nil {
		return errors.New("browser page not configured")
	}
	ctx, cancel := contextWithTimeout()
	defer cancel()
	return a.Web.Load(ctx, dy.LoginURL, false)
}

func (a *Adapter) RefreshGuard() error { return a.C.RefreshGuard() }
