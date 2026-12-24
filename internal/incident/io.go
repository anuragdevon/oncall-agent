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
)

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

func (s *Snapshot) checkIDs() error {
	seen := map[string]bool{}
	add := func(id string) error {
		if id == "" {
			return errors.New("evidence with an empty id")
		}
		if seen[id] {
			return fmt.Errorf("duplicate evidence id %q", id)
		}
		seen[id] = true
		return nil
	}
	var errs []error
	for _, l := range s.Logs {
		errs = append(errs, add(l.ID))
	}
	for _, m := range s.Metrics {
		errs = append(errs, add(m.ID))
	}
	for _, d := range s.Deploys {
		errs = append(errs, add(d.ID))
	}
	for _, c := range s.Config.Changes {
		errs = append(errs, add(c.ID))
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
