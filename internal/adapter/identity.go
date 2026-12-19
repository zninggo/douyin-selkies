package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/zninggo/douyin-selkies/internal/dy"
)

// identityFile lives beside cookies.json/device.json, so the same volume that
// holds the login also holds the browser identity it was created with.
const identityFile = "browser-identity.json"

func loadIdentity(configDir string) (dy.DeviceIdentity, error) {
	raw, err := os.ReadFile(filepath.Join(configDir, identityFile))
	if err != nil {
		return dy.DeviceIdentity{}, err
	}
	var id dy.DeviceIdentity
	if err := json.Unmarshal(raw, &id); err != nil {
		return dy.DeviceIdentity{}, err
	}
	return id, nil
}

func saveIdentity(configDir string, id dy.DeviceIdentity) error {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(configDir, identityFile+".tmp")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(configDir, identityFile))
}
