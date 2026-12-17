// Command mon управляет мониторами в niri: вкл/выкл, режим, частота, поворот,
// масштаб, порядок; сохраняет раскладку в ~/.config/niri/outputs.kdl.
package main

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var saveFlag bool

// Цвет только в терминале и без NO_COLOR (как в jira).
var useColor = os.Getenv("NO_COLOR") == "" && isTTY(os.Stdout)

func isTTY(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func bold(s string) string {
	if !useColor || s == "" {
		return s
	}
	return "\x1b[1m" + s + "\x1b[0m"
}

const (
	gView = "view"
	gSet  = "set"
	gSave = "save"
)

func main() {
	root := &cobra.Command{
		Use:   "mon",
		Short: "Управление мониторами в niri",
		Long: `mon — управление мониторами в niri (обёртка над niri msg output).

Монитор указывается номером из ` + "`mon list`" + `, именем коннектора (DP-2)
или уникальной частью модели/производителя (hisense, q27).

Изменения применяются сразу, но niri держит их только до перезапуска.
Чтобы сохранить их, используй флаг -s или команду ` + "`mon save`" + `: раскладка
запишется в ` + outputsPath() + `.`,
		Example: `  mon                         список мониторов
  mon mode dp-2 2560x1440@180 разрешение и частота
  mon hz 2 144                только частота
  mon rotate q27 portrait     повернуть
  mon order hisense 24g2 q27  слева направо
  mon off hdmi-a-2 -s         выключить и сохранить`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE:          func(*cobra.Command, []string) error { return printList() },
	}
	root.PersistentFlags().BoolVarP(&saveFlag, "save", "s", false, "после изменения сохранить раскладку (как mon save)")
	root.AddGroup(
		&cobra.Group{ID: gView, Title: "Просмотр:"},
		&cobra.Group{ID: gSet, Title: "Настройка:"},
		&cobra.Group{ID: gSave, Title: "Сохранение:"},
	)
	root.SetHelpCommandGroupID(gView)
	root.SetCompletionCommandGroupID(gView)
	root.AddCommand(commands()...)
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "ошибка:", err)
		os.Exit(1)
	}
}

func cmd(use, short, group, example string, args cobra.PositionalArgs, run func([]string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, GroupID: group, Example: example, Args: args,
		RunE: func(_ *cobra.Command, a []string) error { return run(a) }}
}

// После изменения: при -s сохранить и показать список.
func done() error {
	if saveFlag {
		if err := save(false); err != nil {
			return err
		}
	}
	return printList()
}

func printList() error {
	all, err := outputs()
	if err != nil {
		return err
	}
	fmt.Printf("%-3s %-9s %-28s %-20s %-6s %-11s %-12s %s\n", "#", "ВЫХОД", "МОНИТОР", "РЕЖИМ", "МАСШ", "ПОВОРОТ", "ПОЗИЦИЯ", "VRR")
	for i, o := range all {
		name := strings.TrimSpace(o.Make + " " + o.Model)
		if r := []rune(name); len(r) > 28 {
			name = string(r[:27]) + "…"
		}
		if !o.Enabled() {
			fmt.Printf("%s %-9s %-28s выключен\n", bold(fmt.Sprintf("%-3d", i+1)), o.Name, name)
			continue
		}
		mode := "?"
		if m := o.Current(); m != nil {
			mode = modeStr(*m)
		}
		vrr := "—"
		if o.VrrSupported {
			vrr = map[bool]string{true: "вкл", false: "выкл"}[o.VrrEnabled]
		}
		l := o.Logical
		fmt.Printf("%s %-9s %-28s %-20s %-6g %-11s %-12s %s\n", bold(fmt.Sprintf("%-3d", i+1)), o.Name, name, mode,
			l.Scale, tfName(l.Transform), fmt.Sprintf("%d,%d", l.X, l.Y), vrr)
	}
	return nil
}

func parseRes(s string) (w, h int, want float64, err error) {
	want = -1
	res, rate, hasRate := strings.Cut(strings.ToLower(s), "@")
	if _, err = fmt.Sscanf(res, "%dx%d", &w, &h); err != nil {
		return 0, 0, 0, fmt.Errorf("ожидается WxH или WxH@Hz, получено %q", s)
	}
	if hasRate {
		if want, err = strconv.ParseFloat(rate, 64); err != nil {
			return 0, 0, 0, fmt.Errorf("неверная частота %q", rate)
		}
	}
	return
}

var transforms = map[string]string{
	"normal": "normal", "0": "normal", "landscape": "normal",
	"90": "90", "portrait": "90", "left": "90",
	"180": "180", "inverted": "180",
	"270": "270", "right": "270", "portrait-flipped": "270",
	"flipped": "flipped", "flipped-90": "flipped-90", "flipped-180": "flipped-180", "flipped-270": "flipped-270",
}

func save(dry bool) error {
	all, err := outputs()
	if err != nil {
		return err
	}
	kdl := renderKDL(all)
	if dry {
		fmt.Print(kdl)
		return nil
	}
	if err := writeAtomic(outputsPath(), kdl); err != nil {
		return err
	}
	fmt.Println("сохранено в", outputsPath())
	return nil
}

func commands() []*cobra.Command {
	one, two := cobra.ExactArgs(1), cobra.ExactArgs(2)

	list := cmd("list", "Список мониторов", gView, "  mon list", cobra.NoArgs, func([]string) error { return printList() })
	list.Aliases = []string{"ls"}

	modes := cmd("modes <монитор>", "Доступные режимы (* — текущий)", gView, "  mon modes dp-2", one, func(a []string) error {
		o, err := resolve(a[0])
		if err != nil {
			return err
		}
		type key struct{ w, h int }
		groups := map[key][]string{}
		var order []key
		cur := o.Current()
		for _, m := range o.Modes {
			k := key{m.Width, m.Height}
			if _, ok := groups[k]; !ok {
				order = append(order, k)
			}
			s := fmt.Sprintf("%.3f", hz(m))
			if cur != nil && m == *cur {
				s = bold("*" + s)
			} else if m.IsPreferred {
				s += "(рек)"
			}
			groups[k] = append(groups[k], s)
		}
		sort.SliceStable(order, func(i, j int) bool { return order[i].w*order[i].h > order[j].w*order[j].h })
		fmt.Printf("%s (%s %s):\n", o.Name, o.Make, o.Model)
		for _, k := range order {
			fmt.Printf("  %4dx%-5d %s\n", k.w, k.h, strings.Join(groups[k], "  "))
		}
		return nil
	})

	mode := cmd("mode <монитор> <WxH[@Hz]|auto>", "Разрешение (и частота; без @Hz — максимальная)", gSet,
		"  mon mode dp-2 2560x1440\n  mon mode 1 3840x2160@60\n  mon mode hisense auto", two, func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			if a[1] == "auto" {
				if err := niri(o.Name, "mode", "auto"); err != nil {
					return err
				}
				return done()
			}
			w, h, want, err := parseRes(a[1])
			if err != nil {
				return err
			}
			m, err := findMode(o, w, h, want)
			if err != nil {
				return err
			}
			if err := niri(o.Name, "mode", modeStr(m)); err != nil {
				return err
			}
			return done()
		})

	hzCmd := cmd("hz <монитор> <Гц|max>", "Частота обновления при текущем разрешении (берётся ближайшая)", gSet,
		"  mon hz q27 144\n  mon hz 3 max", two, func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			cur := o.Current()
			if cur == nil {
				return fmt.Errorf("%s выключен", o.Name)
			}
			want := -1.0
			if a[1] != "max" {
				if want, err = strconv.ParseFloat(a[1], 64); err != nil {
					return fmt.Errorf("неверная частота %q", a[1])
				}
			}
			m, err := findMode(o, cur.Width, cur.Height, want)
			if err != nil {
				return err
			}
			if err := niri(o.Name, "mode", modeStr(m)); err != nil {
				return err
			}
			return done()
		})

	rotate := cmd("rotate <монитор> <поворот>", "Поворот (против часовой стрелки)", gSet,
		"  mon rotate q27 portrait    # = 90\n  mon rotate q27 right       # = 270\n  mon rotate q27 normal\n\nЗначения: normal|landscape|0, 90|portrait|left, 180|inverted,\n          270|right|portrait-flipped, flipped, flipped-90/180/270\nПосле поворота меняется логическая ширина — выполни `mon order`.", two,
		func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			t, ok := transforms[strings.ToLower(a[1])]
			if !ok {
				return fmt.Errorf("неизвестный поворот %q, см. mon rotate -h", a[1])
			}
			if err := niri(o.Name, "transform", t); err != nil {
				return err
			}
			fmt.Println("подсказка: логический размер изменился, выровняй раскладку: mon order")
			return done()
		})

	scale := cmd("scale <монитор> <число|auto>", "Масштаб (1, 1.25, 1.5, 2…)", gSet, "  mon scale hisense 1.5\n  mon scale 1 auto", two,
		func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			if a[1] != "auto" {
				if _, err := strconv.ParseFloat(a[1], 64); err != nil {
					return fmt.Errorf("неверный масштаб %q", a[1])
				}
			}
			if err := niri(o.Name, "scale", a[1]); err != nil {
				return err
			}
			return done()
		})

	pos := cmd("pos <монитор> <X> <Y> | pos <монитор> auto", "Позиция в логических пикселях", gSet, "  mon pos dp-2 5760 0\n  mon pos 2 auto",
		cobra.RangeArgs(2, 3), func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			if len(a) == 2 {
				if a[1] != "auto" {
					return fmt.Errorf("нужно X Y или auto")
				}
				err = niri(o.Name, "position", "auto")
			} else {
				for _, v := range a[1:] {
					if _, e := strconv.Atoi(v); e != nil {
						return fmt.Errorf("координата %q не целое число", v)
					}
				}
				err = niri(o.Name, "position", "set", "--", a[1], a[2])
			}
			if err != nil {
				return err
			}
			return done()
		})

	orderCmd := cmd("order [монитор...]", "Выстроить мониторы в ряд слева направо, без зазоров", gSet,
		"  mon order hisense 24g2 q27  # заданный порядок\n  mon order                    # текущий порядок, убрать зазоры/наложения",
		cobra.ArbitraryArgs, func(a []string) error {
			all, err := outputs()
			if err != nil {
				return err
			}
			var seq []Output
			seen := map[string]bool{}
			for _, arg := range a {
				o, err := resolve(arg)
				if err != nil {
					return err
				}
				if seen[o.Name] {
					return fmt.Errorf("%s указан дважды", o.Name)
				}
				seen[o.Name] = true
				seq = append(seq, o)
			}
			for _, o := range all { // остальные включённые — следом в текущем порядке
				if o.Enabled() && !seen[o.Name] {
					seq = append(seq, o)
				}
			}
			x := 0
			for _, o := range seq {
				if !o.Enabled() {
					return fmt.Errorf("%s выключен", o.Name)
				}
				if err := niri(o.Name, "position", "set", "--", strconv.Itoa(x), "0"); err != nil {
					return err
				}
				x += o.Logical.Width
			}
			return done()
		})

	vrr := cmd("vrr <монитор> <on|off|on-demand>", "Переменная частота (FreeSync/G-Sync)", gSet, "  mon vrr q27 on\n  mon vrr q27 on-demand", two,
		func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			if !o.VrrSupported {
				return fmt.Errorf("%s не поддерживает VRR", o.Name)
			}
			switch a[1] {
			case "on", "off":
				err = niri(o.Name, "vrr", a[1])
			case "on-demand":
				err = niri(o.Name, "vrr", "--on-demand", "on")
			default:
				return fmt.Errorf("нужно on, off или on-demand")
			}
			if err != nil {
				return err
			}
			return done()
		})

	var force bool
	power := func(action string) func([]string) error {
		return func(a []string) error {
			o, err := resolve(a[0])
			if err != nil {
				return err
			}
			act := action
			if act == "toggle" {
				act = map[bool]string{true: "off", false: "on"}[o.Enabled()]
			}
			if act == "off" && !force && o.Enabled() {
				all, _ := outputs()
				n := 0
				for _, x := range all {
					if x.Enabled() {
						n++
					}
				}
				if n <= 1 {
					return fmt.Errorf("%s — последний включённый монитор; добавь --force, если уверен", o.Name)
				}
			}
			if err := niri(o.Name, act); err != nil {
				return err
			}
			return done()
		}
	}
	on := cmd("on <монитор>", "Включить монитор", gSet, "  mon on hdmi-a-2", one, power("on"))
	off := cmd("off <монитор>", "Выключить монитор", gSet, "  mon off hisense -s", one, power("off"))
	off.Flags().BoolVarP(&force, "force", "f", false, "разрешить выключить последний монитор")
	toggle := cmd("toggle <монитор>", "Включить/выключить (удобно для бинда)", gSet, "  mon toggle hisense", one, power("toggle"))
	toggle.Flags().BoolVarP(&force, "force", "f", false, "разрешить выключить последний монитор")

	var dry bool
	saveCmd := cmd("save", "Сохранить текущую раскладку (переживёт перезапуск niri)", gSave, "  mon save\n  mon save --dry-run", cobra.NoArgs,
		func([]string) error { return save(dry) })
	saveCmd.Flags().BoolVarP(&dry, "dry-run", "n", false, "только показать KDL, не записывать")

	reset := cmd("reset", "Забыть сохранённую раскладку и вернуться к config.kdl", gSave, "  mon reset", cobra.NoArgs, func([]string) error {
		if err := writeAtomic(outputsPath(), "// Пусто — используется config.kdl. Заполняется `mon save`.\n"); err != nil {
			return err
		}
		fmt.Println("сброшено:", outputsPath())
		return printList()
	})

	return []*cobra.Command{list, modes, mode, hzCmd, rotate, scale, pos, orderCmd, vrr, brightCmd(), on, off, toggle, saveCmd, reset}
}
