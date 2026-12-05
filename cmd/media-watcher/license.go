package main

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// importFilebotLicense aktiviert die FileBot-Lizenz aus MW_FILEBOT_LICENSE.
// Nur wenn sich die Datei geändert hat, wird `filebot --license` erneut ausgeführt.
func importFilebotLicense(filebot, stateDir string, log *slog.Logger) {
	path := os.Getenv("MW_FILEBOT_LICENSE")
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		log.Error("FileBot-Lizenz nicht lesbar", "pfad", path, "err", err)
		return
	}
	sum := sha256.Sum256(b)
	hash := hex.EncodeToString(sum[:])
	marker := filepath.Join(stateDir, ".filebot-license.sha256")
	if old, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(old)) == hash {
		log.Debug("FileBot-Lizenz bereits aktiviert")
		return
	}
	out, err := exec.Command(filebot, "--license", path).CombinedOutput()
	if err != nil {
		log.Error("FileBot-Lizenz konnte nicht aktiviert werden", "err", err, "ausgabe", strings.TrimSpace(string(out)))
		return
	}
	_ = os.WriteFile(marker, []byte(hash+"\n"), 0o666)
	log.Info("FileBot-Lizenz aktiviert", "ausgabe", strings.TrimSpace(string(out)))
}
