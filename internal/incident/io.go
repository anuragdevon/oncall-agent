package incident

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// IDs and service names are shown to a model and become part of tool schemas, so a snapshot
// may not smuggle prose into them.
var (
	idPattern   = regexp.MustCompile(`^(L[0-9]{1,9}|D[0-9]{1,6}|C[0-9]{1,6}|M:[A-Za-z0-9_.:/-]{1,120})$`)
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,59}$`)
)

// ValidService reports whether name is safe to show as a service name.
func ValidService(name string) bool { return namePattern.MatchString(name) }

// Load reads a snapshot directory written by Save and checks that evidence IDs are present and unique.
func Load(dir string) (*Snapshot, error) {
	var s Snapshot
	for name, dst := range map[string]any{
		"meta.json": &s.Meta, "metrics.json": &s.Metrics, "deploys.json": &s.Deploys, "config.json": &s.Config,
	} {
		if err := readJSON(filepath.Join(dir, name), dst); err != nil {
			return nil, err
		}
	}
	path := filepath.Join(dir, "logs.jsonl")
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	dec := json.NewDecoder(bufio.NewReader(f))
	for {
		var l LogLine
		if err := dec.Decode(&l); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, fmt.Errorf("%s: after %d lines: %w", path, len(s.Logs), err)
		}
		s.Logs = append(s.Logs, l)
	}
	if err := s.checkIDs(); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	return &s, nil
}

// Save writes s to dir, creating it if needed and replacing files already there.
func Save(dir string, s *Snapshot) error {
	if err := s.checkIDs(); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var logs bytes.Buffer
	enc := json.NewEncoder(&logs)
	enc.SetEscapeHTML(false)
	for _, l := range s.Logs {
		if err := enc.Encode(l); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "logs.jsonl"), logs.Bytes(), 0o644); err != nil {
		return err
	}
	for name, v := range map[string]any{
		"meta.json": s.Meta, "deploys.json": s.Deploys, "config.json": s.Config,
	} {
		if err := writeJSON(filepath.Join(dir, name), v); err != nil {
			return err
		}
	}
	return writeSeries(filepath.Join(dir, "metrics.json"), s.Metrics)
}

// LoadTruth reads truth/<id>.json. Only evals and replay export may call it.
func LoadTruth(path string) (*Truth, error) {
	var t Truth
	if err := readJSON(path, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func SaveTruth(path string, t *Truth) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeJSON(path, t)
}

// checkIDs also covers service names, for the same reason.
func (s *Snapshot) checkIDs() error {
	seen := map[string]bool{}
	add := func(id string) error {
		if !idPattern.MatchString(id) {
			return fmt.Errorf("malformed evidence id %q", id)
		}
		if seen[id] {
			return fmt.Errorf("duplicate evidence id %q", id)
		}
		seen[id] = true
		return nil
	}
	service := func(name string) error {
		if !ValidService(name) {
			return fmt.Errorf("malformed service name %q", name)
		}
		return nil
	}
	errs := []error{service(s.Meta.Alert.Service)}
	for _, v := range s.Meta.Services {
		errs = append(errs, service(v.Name))
		for _, d := range v.DependsOn {
			errs = append(errs, service(d))
		}
	}
	for _, l := range s.Logs {
		errs = append(errs, add(l.ID), service(l.Service))
	}
	for _, m := range s.Metrics {
		errs = append(errs, add(m.ID), service(m.Service))
	}
	for _, d := range s.Deploys {
		errs = append(errs, add(d.ID), service(d.Service))
	}
	for _, c := range s.Config.Changes {
		errs = append(errs, add(c.ID), service(c.Service))
	}
	for name := range s.Config.Current {
		errs = append(errs, service(name))
	}
	return errors.Join(errs...)
}

func readJSON(path string, dst any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func writeJSON(path string, v any) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return err
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// writeSeries puts one series on each line, so files stay small and diffs readable.
func writeSeries(path string, all []Series) error {
	var b bytes.Buffer
	b.WriteString("[")
	for i, m := range all {
		line, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString("\n")
		b.Write(line)
	}
	b.WriteString("\n]\n")
	return os.WriteFile(path, b.Bytes(), 0o644)
}
