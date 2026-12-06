package tui_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestV6FramesAndStyle(t *testing.T) {
	expectedHashes := map[string]string{
		"changes-apply-100x30.txt": "936ac66274edff5557727cc4198a1cd4461c77fe286b2edffd3b65856420d7d3",
		"chat-attach-100x30.txt":   "f534cf799dbef7edd2596178d3bb83554fec6e80ec0af763092b1d4f8e8b98b6",
		"chat-drawer-80x24.txt":    "020b786788f86c79053e0267f20aa910153d58ca550120cd27be6e446db80074",
		"chat-dumb-80x24.txt":      "cc6179a83df6ecd6550307a0a4547e6bd54884eb6a068f3433a6293c8a32083a",
		"chat-idle-100x30.txt":     "9acb366ca8257fe99155ae911ad6f8c42ac0563c455da3024b6cc29c6daff840",
		"chat-outcomes-100x30.txt": "eac5ccd22d4e730245f8cb475064337bf860b5fbafc6c14dfe4a69a36f07ab88",
		"participants-100x30.txt":  "832ef3c4386b87a50d35d34fc088e6f65dd5bbf67835629d5154cae0cf9e2cce",
		"transcript-100x30.txt":    "41110be9edc9ad228521fcd18c0656a9e1fe355da2c28b0cbc4a9f1e08288269",
		"style.md":                 "1591b1b7d356b318a378d9a988eae322bac8f4e376a599465629025024dc63da",
	}

	testdataDir := filepath.Join("testdata", "v6")

	for filename, expectedHash := range expectedHashes {
		t.Run(filename, func(t *testing.T) {
			f, err := os.Open(filepath.Join(testdataDir, filename))
			if err != nil {
				t.Fatalf("failed to open file: %v", err)
			}
			defer func() { _ = f.Close() }()

			h := sha256.New()
			if _, err := io.Copy(h, f); err != nil {
				t.Fatalf("failed to compute hash: %v", err)
			}

			actualHash := fmt.Sprintf("%x", h.Sum(nil))
			if actualHash != expectedHash {
				t.Errorf("SHA-256 mismatch for %s: got %s, want %s", filename, actualHash, expectedHash)
			}
		})
	}
}
