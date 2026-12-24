package remedy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/anuragdevon/oncall-agent/internal/incident"
)

// Validate allows only the three kinds of fix, and only on things the snapshot contains.
func Validate(f incident.Fix, snap incident.Snapshot) error {
	switch f.Kind {
	case incident.FixRollback, incident.FixRestart, incident.FixSetConfig:
	case incident.FixNone:
		return errors.New("fix is none: nothing to run")
	default:
		return fmt.Errorf("%q is not an allowed kind of fix", f.Kind)
	}
	if !slices.ContainsFunc(snap.Meta.Services, func(s incident.Service) bool { return s.Name == f.Service }) {
		return fmt.Errorf("there is no service %q", f.Service)
	}
	if f.Kind != incident.FixSetConfig {
		if f.Key != "" || f.Value != "" {
			return fmt.Errorf("%s takes no key or value", f.Kind)
		}
		if f.Kind == incident.FixRollback &&
			!slices.ContainsFunc(snap.Deploys, func(d incident.Deploy) bool { return d.Service == f.Service && d.Prev != "" }) {
			return fmt.Errorf("%s has no deploy to roll back", f.Service)
		}
		return nil
	}
	current, ok := snap.Config.Current[f.Service][f.Key]
	switch {
	case !ok:
		return fmt.Errorf("%s has no configuration key %q", f.Service, f.Key)
	case f.Value == "":
		return fmt.Errorf("set_config needs a value for %s", f.Key)
	case f.Value == current:
		return fmt.Errorf("%s is already %q", f.Key, f.Value)
	}
	return nil
}

// Key identifies one fix in one run. The target uses it to recognise a repeat, and approvals are
// bound to it. Reason is left out because it changes the wording, not the effect.
func Key(runID string, f incident.Fix) string {
	b, _ := json.Marshal([]string{runID, string(f.Kind), f.Service, f.Key, f.Value}) // strings always marshal
	sum := sha256.Sum256(b)
	return "fix-" + hex.EncodeToString(sum[:16])
}
