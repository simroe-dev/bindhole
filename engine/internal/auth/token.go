package auth

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"bindhole/engine/internal/safefile"
)

const minTokenLength = 16

// LoadToken reads the CLI's API token, and creates one if there is none.
func LoadToken(path string) (string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return createToken(path)
	}
	if err != nil {
		return "", err
	}
	// The token gives full control: refuse one that another user may have chosen or read.
	if !safefile.OwnedByRoot(info) {
		return "", fmt.Errorf("%s: the API token belongs to another user than root: delete the file to get a new one", path)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return "", fmt.Errorf("%s: other users can access the API token (mode %04o): delete the file to get a new token, or run chmod 600 on it", path, mode)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(string(data))
	if len(token) < minTokenLength {
		return "", fmt.Errorf("%s: the API token has fewer than %d characters: delete the file to get a new one", path, minTokenLength)
	}
	return token, nil
}

func createToken(path string) (string, error) {
	token := rand.Text()
	if err := safefile.Create(path, token+"\n", 0o600); err != nil {
		return "", err
	}
	return token, nil
}
