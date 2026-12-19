package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/zninggo/douyin-selkies/internal/atomicfile"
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
	raw, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(configDir, identityFile), raw, 0o600)
}
