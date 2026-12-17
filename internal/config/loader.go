package config

import (
	"fmt"
	"os"

	"github.com/BurntSushi/toml"
)

func Load(path string) (*Roster, error) {
	roster, _, err := LoadWithBytes(path)
	return roster, err
}

// LoadWithBytes reads the roster file once and returns the roster parsed from
// the buffer together with that buffer, so the bytes hashed are the bytes
// parsed.
func LoadWithBytes(path string) (*Roster, []byte, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read roster file: %w", err)
	}
	roster, err := Parse(content)
	if err != nil {
		return nil, content, err
	}
	return roster, content, nil
}

// Parse parses roster bytes and applies defaults.
func Parse(content []byte) (*Roster, error) {
	var roster Roster
	metadata, err := toml.Decode(string(content), &roster)
	if err != nil {
		return nil, fmt.Errorf("failed to parse TOML: %w", err)
	}

	// Check for unknown keys
	if len(metadata.Undecoded()) > 0 {
		var keys []string
		for _, k := range metadata.Undecoded() {
			keys = append(keys, k.String())
		}
		return nil, fmt.Errorf("unknown keys in TOML: %v", keys)
	}

	roster.ApplyDefaults()
	return &roster, nil
}
