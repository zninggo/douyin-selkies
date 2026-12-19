// Package adapter binds the ported dy package to the api.Backend surface.
package adapter

import (
	"errors"
	"fmt"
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
// starts without blocking on Chrome/bdms readiness. When Chrome stays idle on
// about:blank and a measured page identity already exists on disk, we keep it
// idle instead of waking Douyin just to re-read the same machine profile.
func applyIdentity(c *dy.Client, configDir string, web *browser.Web) {
	if id, err := loadIdentity(configDir); err == nil {
		c.SetDeviceIdentity(id)
		if id.Source == "page" {
			logIdentityReport(c.IdentityReport())
			return
		}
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
	return firstPage(a.C.Comments(videoID))
}

func firstPage[T any](p dy.Pager[T]) ([]T, error) {
	items, err := p()
	if err != nil {
		return nil, err
	}
	if items == nil {
		return []T{}, nil
	}
	return items, nil
}

func (a *Adapter) Collected() ([]dy.Video, error) { return firstPage(a.C.Collected()) }

func (a *Adapter) CollectFolders() ([]dy.CollectFolder, error) {
	folders, err := a.C.CollectFolders()
	if err != nil {
		return nil, err
	}
	if folders == nil {
		return []dy.CollectFolder{}, nil
	}
	return folders, nil
}

func (a *Adapter) CreateCollectFolder(name string, public bool) (dy.CollectFolder, error) {
	return a.C.CreateCollectFolder(name, public)
}

func (a *Adapter) PutInCollectFolder(videoID, folderID, folderName string, selected []string) error {
	folder := dy.CollectFolder{ID: folderID, Name: folderName}
	return a.C.PutInCollectFolder(videoID, folder, selected)
}

func (a *Adapter) CollectedMixes() ([]dy.CollectedMix, error) {
	return firstPage(a.C.CollectedMixes())
}

func (a *Adapter) MixVideos(mixID string) ([]dy.Video, error) {
	return firstPage(a.C.MixVideos(mixID))
}

func (a *Adapter) WatchLater() ([]dy.Video, error) { return firstPage(a.C.WatchLater()) }

func (a *Adapter) History() ([]dy.Video, error) { return firstPage(a.C.History()) }

func (a *Adapter) Liked(secUID string) ([]dy.Video, error) {
	if secUID == "" {
		me, err := a.C.Self()
		if err != nil {
			return nil, err
		}
		secUID = me.ID
	}
	return firstPage(a.C.Liked(secUID))
}

func (a *Adapter) Posts(secUID string) ([]dy.Video, error) {
	if secUID == "" {
		me, err := a.C.Self()
		if err != nil {
			return nil, err
		}
		return firstPage(a.C.MyPosts(me.ID))
	}
	return firstPage(a.C.Posts(secUID))
}

func (a *Adapter) FollowFeed() ([]dy.Video, error) { return firstPage(a.C.FollowFeed()) }

func (a *Adapter) FriendFeed() ([]dy.Video, error) { return firstPage(a.C.FriendFeed()) }

func (a *Adapter) Notices() ([]dy.Notice, error) { return firstPage(a.C.Notices()) }

func (a *Adapter) Unread() (int, error) { return a.C.Unread() }

func (a *Adapter) MarkNotInterested(id string) error { return a.C.MarkNotInterested(id) }

func (a *Adapter) SetRecommended(id string, on bool) error { return a.C.SetRecommended(id, on) }

func (a *Adapter) Chats() ([]dy.Chat, error) {
	chats, err := a.C.Chats()
	if err != nil {
		return nil, err
	}
	if chats == nil {
		return []dy.Chat{}, nil
	}
	return chats, nil
}

func (a *Adapter) SendDirectMessage(chatID, text string) (dy.Message, error) {
	chats, err := a.C.Chats()
	if err != nil {
		return dy.Message{}, err
	}
	for _, ch := range chats {
		if ch.ID == chatID || fmt.Sprint(ch.ShortID) == chatID {
			return a.C.SendDirectMessage(ch, text)
		}
	}
	return dy.Message{}, fmt.Errorf("未找到会话 %q", chatID)
}

func (a *Adapter) ShareFriends() ([]dy.Sharee, error) {
	friends, err := a.C.ShareFriends()
	if err != nil {
		return nil, err
	}
	if friends == nil {
		return []dy.Sharee{}, nil
	}
	return friends, nil
}

func (a *Adapter) ShareVideo(videoID, targetID string, dry bool) error {
	friends, err := a.C.ShareFriends()
	if err != nil {
		return err
	}
	var target *dy.Sharee
	for i := range friends {
		if friends[i].ID == targetID || friends[i].UID == targetID {
			target = &friends[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("未找到分享目标 %q", targetID)
	}
	v, err := a.C.Video(videoID)
	if err != nil {
		return err
	}
	return a.C.ShareTo(v, *target, dry)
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
