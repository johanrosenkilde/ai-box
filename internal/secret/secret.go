// Package secret resolves values for environment variables and mounts from
// the host. New kinds of sources are added by registering a Kind.
package secret

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Source produces a value from the host.
type Source interface {
	// Resolve returns the value. ok=false with a nil error means the source
	// is unavailable, for example an unset variable or a missing file. A
	// non-nil error means the lookup itself failed.
	Resolve(ctx context.Context) (value []byte, ok bool, err error)
	// Describe is for messages and never contains the value.
	Describe() string
}

// PathSource is implemented by sources that name a host file. A mount entry
// with such a source mounts the file itself.
type PathSource interface {
	Source
	Path() string
}

// Kind parses source tables of one kind.
type Kind interface {
	// Name is the key in the source table, for example "env".
	Name() string
	Parse(table map[string]any) (Source, error)
}

var (
	mu    sync.RWMutex
	kinds = map[string]Kind{}
)

// Register adds a kind. It panics on a duplicate name.
func Register(k Kind) {
	mu.Lock()
	defer mu.Unlock()
	if _, dup := kinds[k.Name()]; dup {
		panic("secret: duplicate kind " + k.Name())
	}
	kinds[k.Name()] = k
}

// Kinds returns the registered kind names in sorted order.
func Kinds() []string {
	mu.RLock()
	defer mu.RUnlock()
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Parse builds a source from a table that contains exactly one registered
// kind key. The table must not contain other keys.
func Parse(table map[string]any) (Source, error) {
	mu.RLock()
	defer mu.RUnlock()
	var found []string
	var unknown []string
	for key := range table {
		if _, ok := kinds[key]; ok {
			found = append(found, key)
		} else {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(found)
	sort.Strings(unknown)
	switch {
	case len(found) == 0:
		return nil, fmt.Errorf("source table needs one of the keys %s", strings.Join(kindsLocked(), ", "))
	case len(found) > 1:
		return nil, fmt.Errorf("source table has several source keys: %s", strings.Join(found, ", "))
	case len(unknown) > 0:
		return nil, fmt.Errorf("unknown key %q in source table", unknown[0])
	}
	return kinds[found[0]].Parse(table)
}

func kindsLocked() []string {
	names := make([]string, 0, len(kinds))
	for n := range kinds {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
