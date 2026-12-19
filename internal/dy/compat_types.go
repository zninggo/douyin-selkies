package dy

import (
	"cmp"
	"encoding/json"
	"strconv"
	"strings"
)

// flexID unmarshals JSON IDs encoded as either strings or bare integers.
type flexID string

func (s *flexID) UnmarshalJSON(b []byte) error {
	if len(b) == 0 || string(b) == "null" {
		*s = ""
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = flexID(v)
		return nil
	}
	*s = flexID(strings.TrimSpace(string(b)))
	return nil
}

type stickerURL struct {
	URI  string   `json:"uri"`
	URLs []string `json:"url_list"`
}

// DMSticker is kept as a minimal payload shape referenced by comment publishing.
type DMSticker struct {
	Name        string          `json:"display_name"`
	ID          json.RawMessage `json:"id"`
	IDStr       string          `json:"id_str"`
	GIFID       json.RawMessage `json:"single_hey_can_id"`
	Package     json.RawMessage `json:"origin_package_id"`
	Type        string          `json:"animate_type"`
	StickerType int             `json:"sticker_type"`
	Author      struct {
		SecUID string `json:"sec_uid"`
	} `json:"author"`
	Resource      int `json:"resource_type"`
	Width, Height int
	Static        stickerURL `json:"static_url"`
	Animated      stickerURL `json:"animate_url"`
	Outcomes      []struct {
		URL string `json:"static_url"`
	} `json:"static_url_list"`
}

func (s DMSticker) stickerID() string {
	id := cmp.Or(s.IDStr, strings.Trim(string(s.ID), `"`))
	if n, err := strconv.ParseUint(id, 10, 64); err == nil && n != 0 {
		return strconv.FormatUint(n, 10)
	}
	return ""
}
