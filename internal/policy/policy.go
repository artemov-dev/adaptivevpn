// Package policy defines and stores the shared routing policy.
package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

const (
	Path        = "/v1/policy"
	Directory   = "policy"
	Filename    = "current.json"
	maxBytes    = 4 << 20
	maxPrefixes = 65536
	maxApps     = 4096
	dateLayout  = "2006-01-02"
)

type Document struct {
	SchemaVersion int            `json:"schema_version"`
	Revision      uint64         `json:"revision"`
	RUDate        string         `json:"ru_date"`
	RUIPv4        []netip.Prefix `json:"ru_ipv4"`
	ExcludedApps  []string       `json:"android_excluded_packages"`
}

// ErrRollback means the platform could not restore the previous routing rules.
var ErrRollback = errors.New("could not restore the previous routing policy")

var packageName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

func ValidPackageName(name string) bool {
	return len(name) <= 255 && packageName.MatchString(name)
}

// Exclude private and special-use ranges, including any prefix spanning one.
var specialIPv4 = func() []netip.Prefix {
	var prefixes []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.31.196.0/24", "192.52.193.0/24", "192.88.99.0/24", "192.168.0.0/16",
		"192.175.48.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24",
		"224.0.0.0/3",
	} {
		prefixes = append(prefixes, netip.MustParsePrefix(s))
	}
	return prefixes
}()

func publicPrefix(prefix netip.Prefix) bool {
	if !prefix.Addr().Is4() || prefix != prefix.Masked() {
		return false
	}
	for _, special := range specialIPv4 {
		if prefix.Overlaps(special) {
			return false
		}
	}
	return true
}

func (doc Document) validate() error {
	if doc.SchemaVersion != 1 || doc.Revision == 0 {
		return errors.New("invalid policy schema version or revision")
	}
	if _, err := time.Parse(dateLayout, doc.RUDate); err != nil {
		return errors.New("invalid RU snapshot date")
	}
	if len(doc.RUIPv4) == 0 || len(doc.RUIPv4) > maxPrefixes {
		return errors.New("invalid number of RU prefixes")
	}
	for i, prefix := range doc.RUIPv4 {
		if !publicPrefix(prefix) {
			return fmt.Errorf("RU prefix %d is not a canonical public IPv4 network", i+1)
		}
		if i > 0 {
			previous := doc.RUIPv4[i-1]
			if !previous.Addr().Less(prefix.Addr()) || previous.Overlaps(prefix) {
				return errors.New("RU prefixes must be ordered and disjoint")
			}
		}
	}
	if doc.ExcludedApps == nil || len(doc.ExcludedApps) > maxApps {
		return errors.New("invalid Android package list")
	}
	for i, name := range doc.ExcludedApps {
		if !ValidPackageName(name) || (i > 0 && doc.ExcludedApps[i-1] >= name) {
			return errors.New("Android package names must be valid, unique and sorted")
		}
	}
	return nil
}

func decode(reader io.Reader, target any, strict bool) error {
	limited := &io.LimitedReader{R: reader, N: maxBytes + 1}
	decoder := json.NewDecoder(limited)
	if strict {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF || limited.N == 0 {
		return errors.New("expected a single JSON document within the size limit")
	}
	return nil
}

func Decode(reader io.Reader) (Document, error) {
	var doc Document
	if err := decode(reader, &doc, true); err != nil {
		return Document{}, fmt.Errorf("read routing policy: %w", err)
	}
	return doc, doc.validate()
}

func Read(path string) (Document, error) {
	file, err := os.Open(path)
	if err != nil {
		return Document{}, err
	}
	defer file.Close()
	return Decode(file)
}

// Write replaces the whole policy in the same directory after validation.
func Write(path string, doc Document) error {
	if err := doc.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(data)+1 > maxBytes {
		return errors.New("routing policy exceeds the size limit")
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".policy-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(append(data, '\n'))
	if err := errors.Join(writeErr, file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (doc Document) SameRules(other Document) bool {
	return doc.RUDate == other.RUDate && slices.Equal(doc.RUIPv4, other.RUIPv4) &&
		slices.Equal(doc.ExcludedApps, other.ExcludedApps)
}
