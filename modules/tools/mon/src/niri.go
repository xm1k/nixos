package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Mode struct {
	Width       int  `json:"width"`
	Height      int  `json:"height"`
	RefreshRate int  `json:"refresh_rate"` // мГц
	IsPreferred bool `json:"is_preferred"`
}

type Logical struct {
	X         int     `json:"x"`
	Y         int     `json:"y"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	Scale     float64 `json:"scale"`
	Transform string  `json:"transform"`
}

type Output struct {
	Name         string   `json:"name"`
	Make         string   `json:"make"`
	Model        string   `json:"model"`
	Serial       *string  `json:"serial"`
	Modes        []Mode   `json:"modes"`
	CurrentMode  *int     `json:"current_mode"`
	VrrSupported bool     `json:"vrr_supported"`
	VrrEnabled   bool     `json:"vrr_enabled"`
	Logical      *Logical `json:"logical"`
}

func (o Output) Enabled() bool { return o.Logical != nil && o.CurrentMode != nil }

func (o Output) Current() *Mode {
	if o.CurrentMode == nil || *o.CurrentMode >= len(o.Modes) {
		return nil
	}
	return &o.Modes[*o.CurrentMode]
}

func hz(m Mode) float64 { return float64(m.RefreshRate) / 1000 }

func modeStr(m Mode) string { return fmt.Sprintf("%dx%d@%.3f", m.Width, m.Height, hz(m)) }

// "Normal" -> "normal", "_90" -> "90", "Flipped90" -> "flipped-90"
func tfName(s string) string {
	s = strings.ToLower(strings.TrimPrefix(s, "_"))
	if strings.HasPrefix(s, "flipped") && len(s) > 7 {
		s = "flipped-" + strings.TrimPrefix(s[7:], "_")
	}
	return s
}

func outputs() ([]Output, error) {
	out, err := exec.Command("niri", "msg", "--json", "outputs").Output()
	if err != nil {
		return nil, fmt.Errorf("niri msg outputs: %w (niri запущен?)", err)
	}
	m := map[string]Output{}
	if err := json.Unmarshal(out, &m); err != nil {
		return nil, err
	}
	res := make([]Output, 0, len(m))
	for _, o := range m {
		res = append(res, o)
	}
	sort.Slice(res, func(i, j int) bool {
		a, b := res[i], res[j]
		if a.Enabled() != b.Enabled() {
			return a.Enabled()
		}
		if a.Enabled() && a.Logical.X != b.Logical.X {
			return a.Logical.X < b.Logical.X
		}
		return a.Name < b.Name
	})
	return res, nil
}

// Номер из `mon list`, имя коннектора или уникальная подстрока имени/производителя/модели.
func resolve(arg string) (Output, error) {
	all, err := outputs()
	if err != nil {
		return Output{}, err
	}
	if n, err := strconv.Atoi(arg); err == nil {
		if n < 1 || n > len(all) {
			return Output{}, fmt.Errorf("нет монитора №%d (всего %d)", n, len(all))
		}
		return all[n-1], nil
	}
	for _, o := range all {
		if strings.EqualFold(o.Name, arg) {
			return o, nil
		}
	}
	q := strings.ToLower(arg)
	var hits []Output
	for _, o := range all {
		if strings.Contains(strings.ToLower(o.Name+" "+o.Make+" "+o.Model), q) {
			hits = append(hits, o)
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return Output{}, fmt.Errorf("монитор %q не найден, см. `mon list`", arg)
	}
	names := []string{}
	for _, h := range hits {
		names = append(names, h.Name)
	}
	return Output{}, fmt.Errorf("%q подходит к нескольким: %s", arg, strings.Join(names, ", "))
}

func niri(args ...string) error {
	cmd := exec.Command("niri", append([]string{"msg", "output"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("niri msg output %s: %s", strings.Join(args, " "), strings.TrimSpace(string(out)))
	}
	return nil
}

// Найти режим: WxH и ближайшая частота (want<0 — максимальная).
func findMode(o Output, w, h int, want float64) (Mode, error) {
	var best *Mode
	for i := range o.Modes {
		m := &o.Modes[i]
		if m.Width != w || m.Height != h {
			continue
		}
		if best == nil {
			best = m
			continue
		}
		if want < 0 {
			if m.RefreshRate > best.RefreshRate {
				best = m
			}
		} else if math.Abs(hz(*m)-want) < math.Abs(hz(*best)-want) {
			best = m
		}
	}
	if best == nil {
		return Mode{}, fmt.Errorf("%s не поддерживает %dx%d, см. `mon modes %s`", o.Name, w, h, o.Name)
	}
	return *best, nil
}

func outputsPath() string {
	if p := os.Getenv("MON_OUTPUTS"); p != "" {
		return p
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "niri", "outputs.kdl")
}

func renderKDL(all []Output) string {
	var b strings.Builder
	b.WriteString("// Сгенерировано `mon save`. Сброс: `mon reset`.\n")
	for _, o := range all {
		fmt.Fprintf(&b, "\noutput %q {\n", o.Name)
		if !o.Enabled() {
			b.WriteString("    off\n}\n")
			continue
		}
		if m := o.Current(); m != nil {
			fmt.Fprintf(&b, "    mode %q\n", modeStr(*m))
		}
		l := o.Logical
		fmt.Fprintf(&b, "    scale %s\n", strconv.FormatFloat(l.Scale, 'f', -1, 64))
		fmt.Fprintf(&b, "    transform %q\n", tfName(l.Transform))
		fmt.Fprintf(&b, "    position x=%d y=%d\n", l.X, l.Y)
		if o.VrrEnabled {
			b.WriteString("    variable-refresh-rate\n")
		}
		b.WriteString("}\n")
	}
	return b.String()
}

// Атомарная запись: niri не прочитает полуфайл.
func writeAtomic(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
