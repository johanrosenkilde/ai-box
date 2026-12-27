package status

import (
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
)

// Sweep cleans up after launchers that are gone. A box whose lock is free
// and whose status file says anything but stopped gets a stopped status, and
// the folder of a stealth box is removed. Boxes whose lock is held are left
// alone.
func Sweep(store *box.Store, now time.Time) error {
	all, err := store.List()
	if err != nil {
		return err
	}
	for _, b := range all {
		if store.IsRunning(b.ID) {
			continue
		}
		if b.Stealth {
			if err := store.RemoveStealthEntry(b.ID); err != nil {
				return err
			}
			continue
		}
		dir := store.StatusDir(b.ID)
		st, ok, err := Read(dir)
		if err != nil || !ok || st.State == Stopped {
			continue
		}
		st.State, st.Since, st.Checked = Stopped, now.UTC(), now.UTC()
		if err := Write(dir, st); err != nil {
			return err
		}
	}
	return nil
}
