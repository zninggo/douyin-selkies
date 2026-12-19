package media

import (
	"sort"
	"strconv"
	"strings"
	"time"
)

// Frames is a video's seek preview: small frames laid out Cols×Rows to a
// sprite sheet, the sheets at URLs in order, the frame for a moment shown over
// the progress bar where the pointer is. Douyin and Hongguo (big_thumbs) and
// YouTube (storyboards) space them every Interval; Bilibili (videoshot) gives
// each frame's time in Times.
type Frames struct {
	URLs       []string
	N          int // frames in all
	Cols, Rows int // frames across and down a sheet
	W, H       int // a frame's pixels
	Interval   time.Duration
	Times      []time.Duration // each frame's time, in order; nil when every Interval
}

// maxFrameSheet is the largest side a sheet may claim, past which its numbers
// make no sense. Douyin's are 680×1200, YouTube's 800×450, Bilibili's
// 1600×900 or, in HD, 4800×2700 (2026-12-11).
const maxFrameSheet = 8192

// At is where the frame for d is: the sheet's address and the frame's box in
// it, in the sheet's pixels. ok is false where there is none.
func (f *Frames) At(d time.Duration) (url string, x, y, w, h int, ok bool) {
	if f == nil || f.N <= 0 || f.Cols <= 0 || f.Rows <= 0 || f.W <= 0 || f.H <= 0 {
		return "", 0, 0, 0, 0, false
	}
	var i int
	switch {
	case len(f.Times) > 0:
		i = sort.Search(len(f.Times), func(i int) bool { return f.Times[i] > d }) - 1
	case f.Interval > 0:
		i = int(d / f.Interval)
	default:
		return "", 0, 0, 0, 0, false
	}
	i = min(max(i, 0), f.N-1)
	per := f.Cols * f.Rows
	sheet := i / per
	if sheet >= len(f.URLs) || f.URLs[sheet] == "" {
		return "", 0, 0, 0, 0, false
	}
	k := i % per
	return f.URLs[sheet], k % f.Cols * f.W, k / f.Cols * f.H, f.W, f.H, true
}

// SheetSize is a whole sheet's longer side, the size it is asked for at.
func (f *Frames) SheetSize() int {
	return max(f.Cols*f.W, f.Rows*f.H)
}

// valid is f, or nil when it has no frame or a sheet too big to decode.
func (f *Frames) valid() *Frames {
	if _, _, _, _, _, ok := f.At(0); !ok || f.Cols*f.W > maxFrameSheet || f.Rows*f.H > maxFrameSheet {
		return nil
	}
	return f
}

// BigThumb is one entry of ByteDance's big_thumbs, as Douyin's aweme and
// Hongguo's video_model give them.
type BigThumb struct {
	N        int      `json:"img_num"`
	URL      string   `json:"img_url"`
	URLs     []string `json:"img_urls"` // one a sheet
	Cols     int      `json:"img_x_len"`
	Rows     int      `json:"img_y_len"`
	W        int      `json:"img_x_size"`
	H        int      `json:"img_y_size"`
	Interval float64  `json:"interval"` // s
}

// BigThumbFrames is the frames of big_thumbs, nil if it has none or they make
// no sense.
func BigThumbFrames(bt []BigThumb) *Frames {
	if len(bt) == 0 {
		return nil
	}
	b := bt[0]
	urls := b.URLs
	if len(urls) == 0 && b.URL != "" {
		urls = []string{b.URL}
	}
	f := &Frames{URLs: urls, N: b.N, Cols: b.Cols, Rows: b.Rows, W: b.W, H: b.H,
		Interval: time.Duration(b.Interval * float64(time.Second))}
	return f.valid()
}

// VideoshotFrames is Bilibili's /x/player/videoshot data: sheets of
// Cols×Rows frames, index holding each frame's second after a leading 0 that
// stands for none (2026-12-11: 33 entries for the 32 frames of a sheet).
func VideoshotFrames(images []string, cols, rows, w, h int, index []int64) *Frames {
	if len(index) < 2 {
		return nil
	}
	times := make([]time.Duration, len(index)-1)
	for i, s := range index[1:] {
		times[i] = time.Duration(s) * time.Second
	}
	f := &Frames{URLs: images, N: min(len(times), len(images)*cols*rows), Cols: cols, Rows: rows, W: w, H: h, Times: times}
	return f.valid()
}

// StoryboardFrames is YouTube's playerStoryboardSpecRenderer.spec: a URL
// template, then levels of w#h#count#cols#rows#intervalMs#name#sigh, from the
// smallest frames up. It takes the largest level at most maxW wide; a level
// with interval 0 spreads its frames over dur.
func StoryboardFrames(spec string, dur time.Duration, maxW int) *Frames {
	parts := strings.Split(spec, "|")
	if len(parts) < 2 {
		return nil
	}
	var best *Frames
	for lvl, raw := range parts[1:] {
		fs := strings.Split(raw, "#")
		if len(fs) < 8 {
			continue
		}
		var n [6]int
		for i := range n {
			n[i], _ = strconv.Atoi(fs[i])
		}
		w, h, count, cols, rows, ms := n[0], n[1], n[2], n[3], n[4], n[5]
		if w <= 0 || w > maxW || count <= 0 || cols <= 0 || rows <= 0 {
			continue
		}
		interval := time.Duration(ms) * time.Millisecond
		if interval <= 0 {
			if dur <= 0 {
				continue
			}
			interval = dur / time.Duration(count)
		}
		name, sigh := fs[6], fs[7]
		base := strings.ReplaceAll(parts[0], "$L", strconv.Itoa(lvl))
		sheets := (count + cols*rows - 1) / (cols * rows)
		urls := make([]string, sheets)
		for i := range urls {
			u := strings.ReplaceAll(base, "$N", strings.ReplaceAll(name, "$M", strconv.Itoa(i)))
			if sigh != "" {
				u += "&sigh=" + sigh
			}
			urls[i] = u
		}
		if f := (&Frames{URLs: urls, N: count, Cols: cols, Rows: rows, W: w, H: h, Interval: interval}).valid(); f != nil {
			best = f
		}
	}
	return best
}
