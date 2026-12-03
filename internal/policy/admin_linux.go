//go:build linux

package policy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"golang.org/x/sys/unix"
)

func Admin(ctx context.Context, dir string, args []string, output io.Writer) error {
	if len(args) == 0 || len(args) > 2 {
		return errors.New("expected show, list-apps, refresh-ru [date], add-app <package>, or remove-app <package>")
	}
	path := filepath.Join(dir, Filename)
	var snapshot RUSnapshot
	var name string
	switch args[0] {
	case "show", "list-apps":
		if len(args) != 1 {
			return fmt.Errorf("%s takes no arguments", args[0])
		}
		doc, err := Read(path)
		if err != nil {
			return err
		}
		if args[0] == "show" {
			return json.NewEncoder(output).Encode(doc)
		}
		for _, name := range doc.ExcludedApps {
			if _, err := fmt.Fprintln(output, name); err != nil {
				return err
			}
		}
		return nil
	case "refresh-ru":
		var date string
		if len(args) == 2 {
			date = args[1]
		}
		client := &http.Client{
			Timeout:       25 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
		var err error
		snapshot, err = FetchRU(ctx, client, date)
		if err != nil {
			return err
		}
	case "add-app", "remove-app":
		if len(args) != 2 || !ValidPackageName(args[1]) {
			return errors.New("specify a valid Android package name")
		}
		name = args[1]
	default:
		return errors.New("unknown policy command")
	}

	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	before, err := Read(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if args[0] != "refresh-ru" {
			return errors.New("initialize the policy with refresh-ru first")
		}
		before = Document{SchemaVersion: 1, ExcludedApps: []string{}}
	}

	next := before
	if args[0] == "refresh-ru" {
		if snapshot.Date < before.RUDate {
			return errors.New("RIPEstat returned an older snapshot; current policy retained")
		}
		next.RUDate = snapshot.Date
		next.RUIPv4 = snapshot.Prefixes
	} else {
		i, exists := slices.BinarySearch(before.ExcludedApps, name)
		switch {
		case args[0] == "add-app" && !exists:
			next.ExcludedApps = slices.Insert(slices.Clone(before.ExcludedApps), i, name)
		case args[0] == "remove-app" && exists:
			next.ExcludedApps = slices.Delete(slices.Clone(before.ExcludedApps), i, i+1)
		}
	}
	if !next.SameRules(before) {
		if next.Revision == math.MaxUint64 {
			return errors.New("policy revision counter exhausted")
		}
		next.Revision++
		if err := Write(path, next); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(output, "Policy revision %d, RU snapshot %s, %d IPv4 prefixes, %d excluded Android packages\n",
		next.Revision, next.RUDate, len(next.RUIPv4), len(next.ExcludedApps))
	return err
}
