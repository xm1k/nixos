package main

// Яркость по DDC/CI через ddcutil. Связь «выход niri → шина i2c» кешируется
// в ~/.cache/mon/ddc.json (detect медленный); при ошибке — повторный detect.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"
)

func ddcCachePath() string {
	d := os.Getenv("XDG_CACHE_HOME")
	if d == "" {
		h, _ := os.UserHomeDir()
		d = filepath.Join(h, ".cache")
	}
	return filepath.Join(d, "mon", "ddc.json")
}

func ddcutil(args ...string) (string, error) {
	out, err := exec.Command("ddcutil", args...).CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if strings.Contains(s, "ermission") || strings.Contains(s, "No /dev/i2c") || strings.Contains(s, "i2c-dev") {
			s += "\nподсказка: нужен доступ к /dev/i2c-* (группа i2c) — перелогинься после nixos-rebuild"
		}
		if s == "" {
			s = err.Error()
		}
		return s, fmt.Errorf("ddcutil: %s", s)
	}
	return s, nil
}

// detect: выход (HDMI-A-1) → шина; -1 — DDC/CI не поддерживается.
func ddcDetect() (map[string]int, error) {
	out, err := ddcutil("detect", "--terse")
	if err != nil {
		return nil, err
	}
	m := map[string]int{}
	bus, invalid := -1, false
	for _, ln := range strings.Split(out, "\n") {
		t := strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(t, "Display "):
			bus, invalid = -1, false
		case strings.HasPrefix(t, "Invalid display"):
			bus, invalid = -1, true
		case strings.HasPrefix(t, "I2C bus:"):
			f := strings.TrimSpace(strings.TrimPrefix(t, "I2C bus:"))
			bus, _ = strconv.Atoi(strings.TrimPrefix(f, "/dev/i2c-"))
		case strings.HasPrefix(t, "DRM connector:"), strings.HasPrefix(t, "DRM_connector:"):
			c := strings.TrimSpace(t[strings.Index(t, ":")+1:])
			if i := strings.Index(c, "-"); i >= 0 && strings.HasPrefix(c, "card") {
				c = c[i+1:]
			}
			if invalid {
				m[c] = -1
			} else {
				m[c] = bus
			}
		}
	}
	if len(m) == 0 { // ddcutil при EACCES завершается с 0 и «No displays found»
		if strings.Contains(out, "EACCES") || strings.Contains(out, "cannot be opened") {
			return nil, fmt.Errorf("нет доступа к /dev/i2c-*\nподсказка: нужна группа i2c (перелогинься после nixos-rebuild);\n          если права root:root 0600 — sudo udevadm trigger --subsystem-match=i2c-dev или перезагрузка")
		}
		return nil, fmt.Errorf("ddcutil не нашёл ни одного монитора")
	}
	if b, err := json.Marshal(m); err == nil {
		_ = os.MkdirAll(filepath.Dir(ddcCachePath()), 0o755)
		_ = writeAtomic(ddcCachePath(), string(b))
	}
	return m, nil
}

type ddcMap struct {
	mu       sync.Mutex
	m        map[string]int
	detected bool
}

func (d *ddcMap) redetect() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.detected {
		return nil
	}
	m, err := ddcDetect()
	if err != nil {
		return err
	}
	d.m, d.detected = m, true
	return nil
}

func (d *ddcMap) bus(name string) (int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	b, ok := d.m[name]
	return b, ok
}

func loadDDC(force bool) (*ddcMap, error) {
	d := &ddcMap{m: map[string]int{}}
	if !force {
		if b, err := os.ReadFile(ddcCachePath()); err == nil && json.Unmarshal(b, &d.m) == nil && len(d.m) > 0 {
			return d, nil
		}
	}
	return d, d.redetect()
}

func getBright(bus int) (cur, max int, err error) {
	out, err := ddcutil("--bus", strconv.Itoa(bus), "getvcp", "10", "--brief")
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out) // VCP 10 C 30 100
	if len(f) < 5 || f[0] != "VCP" {
		return 0, 0, fmt.Errorf("непонятный ответ ddcutil: %q", out)
	}
	cur, e1 := strconv.Atoi(f[3])
	max, e2 := strconv.Atoi(f[4])
	if e1 != nil || e2 != nil {
		return 0, 0, fmt.Errorf("непонятный ответ ddcutil: %q", out)
	}
	return cur, max, nil
}

func setBright(bus, v int) error {
	_, err := ddcutil("--bus", strconv.Itoa(bus), "--noverify", "setvcp", "10", strconv.Itoa(v))
	return err
}

// "40", "40%", "+10", "-10" → абсолютное значение в [0, max].
func parseLevel(s string, cur, max int) (int, error) {
	t := strings.TrimSuffix(s, "%")
	rel := strings.HasPrefix(t, "+") || strings.HasPrefix(t, "-")
	n, err := strconv.Atoi(t)
	if err != nil {
		return 0, fmt.Errorf("неверная яркость %q (нужно 40, +10 или -10)", s)
	}
	if rel {
		n += cur
	}
	return min(max, maxInt(0, n)), nil
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func brightCmd() *cobra.Command {
	c := &cobra.Command{
		Use:                "bright [монитор|all] [значение]",
		Aliases:            []string{"br", "brightness"},
		Short:              "Яркость по DDC/CI (на каждый монитор)",
		GroupID:            gSet,
		Example:            "  mon bright                 яркость всех мониторов\n  mon bright q27             одного\n  mon bright q27 60          установить\n  mon bright 24g2 +10        прибавить\n  mon bright all -10         убавить у всех\n  mon bright --detect        пересканировать шины i2c\n\nЗначение не сохраняется в outputs.kdl — его хранит сам монитор.",
		DisableFlagParsing: true, // чтобы -10 не считался флагом
	}
	c.RunE = func(cmd *cobra.Command, raw []string) error {
		var a []string
		force := false
		for _, s := range raw {
			switch s {
			case "-h", "--help":
				return cmd.Help()
			case "--detect", "-d":
				force = true
			case "-s", "--save":
			default:
				a = append(a, s)
			}
		}
		if len(a) > 2 {
			return fmt.Errorf("слишком много аргументов, см. mon bright -h")
		}
		all, err := outputs()
		if err != nil {
			return err
		}
		targets, nums := all, make([]int, len(all)) // nums — номер как в mon list
		for i := range all {
			nums[i] = i + 1
		}
		if len(a) > 0 && !strings.EqualFold(a[0], "all") {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			targets, nums = []Output{o}, []int{0}
			for i, x := range all {
				if x.Name == o.Name {
					nums[0] = i + 1
				}
			}
		}
		level := ""
		if len(a) == 2 {
			level = a[1]
			if _, err := parseLevel(level, 0, 100); err != nil {
				return err
			}
		}
		d, err := loadDDC(force)
		if err != nil {
			return err
		}
		lines := make([]string, len(targets))
		failed := make([]bool, len(targets))
		var wg sync.WaitGroup
		for i, o := range targets {
			wg.Add(1)
			go func(i int, o Output) {
				defer wg.Done()
				res, err := brightOne(d, o.Name, level)
				if err != nil {
					res, failed[i] = "ошибка: "+strings.ReplaceAll(err.Error(), "\n", "\n              "), true
				}
				name := strings.TrimSpace(o.Make + " " + o.Model)
				if r := []rune(name); len(r) > 28 {
					name = string(r[:27]) + "…"
				}
				lines[i] = fmt.Sprintf("%s %-9s %-28s %s", bold(fmt.Sprintf("%-3d", nums[i])), o.Name, name, res)
			}(i, o)
		}
		wg.Wait()
		fmt.Printf("%-3s %-9s %-28s %s\n", "#", "ВЫХОД", "МОНИТОР", "ЯРКОСТЬ")
		for _, l := range lines {
			fmt.Println(l)
		}
		if len(targets) == 1 && failed[0] {
			return fmt.Errorf("не удалось")
		}
		return nil
	}
	return c
}

// Одна попытка по кешу, при неудаче — повторный detect и ещё одна.
func brightOne(d *ddcMap, name, level string) (string, error) {
	var lastErr error
	for try := 0; try < 2; try++ {
		if try == 1 {
			if err := d.redetect(); err != nil {
				return "", err
			}
		}
		bus, ok := d.bus(name)
		if !ok {
			lastErr = fmt.Errorf("не найден в ddcutil detect")
			continue
		}
		if bus < 0 {
			if try == 0 && !d.detected {
				continue
			}
			return "— (нет DDC/CI)", nil
		}
		cur, max, err := getBright(bus)
		if err != nil {
			lastErr = err
			continue
		}
		if level == "" {
			return fmt.Sprintf("%d/%d", cur, max), nil
		}
		v, err := parseLevel(level, cur, max)
		if err != nil {
			return "", err
		}
		if v != cur {
			if err := setBright(bus, v); err != nil {
				lastErr = err
				continue
			}
		}
		return fmt.Sprintf("%d → %d/%d", cur, v, max), nil
	}
	return "", lastErr
}
