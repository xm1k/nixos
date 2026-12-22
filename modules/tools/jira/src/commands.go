package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"
	"unsafe"

	"github.com/spf13/cobra"
)

func table() *tabwriter.Writer { return tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0) }

func idLabel(id int) string {
	if id <= 0 {
		return ""
	}
	return bold(strconv.Itoa(id))
}

func ago(t time.Time) string {
	switch d := time.Since(t); {
	case d < time.Minute:
		return "только что"
	case d < time.Hour:
		return fmt.Sprintf("%d мин назад", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d ч назад", int(d.Hours()))
	}
	return t.Format("02.01 15:04")
}

// syncFirst refreshes the cache in the foreground when -s is given.
func syncFirst(sync bool) error {
	if sync {
		return runNow(&Op{Kind: "sync"})
	}
	return nil
}

// ---- list / current / epics -----------------------------------------------------

func listCmd() *cobra.Command {
	var all, sync bool
	cmd := &cobra.Command{
		Use:       "list [e|epic|t|ticket]",
		Aliases:   []string{"ls", "l"},
		Short:     "Мои задачи из кэша и очередь (e — только эпики, t — только тикеты)",
		Args:      cobra.MaximumNArgs(1),
		ValidArgs: []string{"epic", "ticket"},
		RunE: func(_ *cobra.Command, args []string) error {
			kind := ""
			if len(args) == 1 {
				kind = map[string]string{"e": "epic", "epic": "epic", "t": "ticket", "ticket": "ticket"}[strings.ToLower(args[0])]
				if kind == "" {
					return fmt.Errorf("неизвестный фильтр %q: e|epic или t|ticket", args[0])
				}
			}
			if err := syncFirst(sync); err != nil {
				return err
			}
			return printList(all, kind)
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "включая закрытые за 2 недели и Verified")
	cmd.Flags().BoolVarP(&sync, "sync", "s", false, "сначала обновить кэш (ждать Jira)")
	return cmd
}

// printList shows cached issues with pending moves on top; kind "epic" or
// "ticket" keeps only epics or only tickets.
func printList(all bool, kind string) error {
	cache, q := loadCache(), loadQueue()
	keep := func(epic bool) bool { return kind == "" || (kind == "epic") == epic }
	moving, syncQueued := map[string]string{}, false
	for _, op := range q.Pending {
		switch op.Kind {
		case "create":
			if keep(strings.EqualFold(op.Issue.Type, "Epic")) {
				line := op.Issue.Summary
				if op.Issue.Estimate != "" {
					line += "  " + blue(op.Issue.Estimate)
				}
				fmt.Printf("%s %s  %s\n", bold("@"+strconv.Itoa(op.ID)), yellow("⏳ создаётся"), line)
			}
		case "move":
			moving[op.Key] = op.Target
		case "sync":
			syncQueued = true
		}
	}
	issues := append([]Item(nil), cache.Issues...)
	if kind == "epic" { // my epics that are not on the board too
		for _, e := range cache.Epics {
			if !containsKey(cache.Issues, e.Key) {
				issues = append(issues, e)
			}
		}
	}
	sort.SliceStable(issues, func(i, j int) bool {
		return cache.columnOf(issues[i].StatusID) < cache.columnOf(issues[j].StatusID)
	})
	byCol := map[int][]boardCell{}
	for _, is := range issues {
		to, isMoving := moving[is.Key]
		if !keep(cache.isEpic(is)) || !all && hidden(is) && !isMoving {
			continue
		}
		head := strconv.Itoa(is.ID) + " " + is.Key
		colored := idLabel(is.ID) + " " + dim(is.Key)
		if is.ID <= 0 {
			head, colored = is.Key, dim(is.Key)
		}
		if is.Estimate > 0 {
			est := formatDuration(is.Estimate)
			head += "  " + est
			colored += "  " + blue(est)
		}
		if isMoving {
			head += " → " + to + " ⏳"
			colored += " " + yellow("→ "+to+" ⏳")
			delete(moving, is.Key)
		}
		c := cache.columnOf(is.StatusID)
		byCol[c] = append(byCol[c], boardCell{head, colored, is.Summary, is.Category, is.Estimate})
	}
	printBoard(cache, byCol)
	total, noEstimate := 0, 0
	for _, cells := range byCol {
		for _, cell := range cells {
			total += cell.estimate
			if cell.estimate == 0 {
				noEstimate++
			}
		}
	}
	if total > 0 {
		fmt.Printf("%s %s", dim("оценка:"), bold(formatDuration(total)))
		if noEstimate > 0 {
			fmt.Printf(" %s", dim(fmt.Sprintf("· без оценки: %d", noEstimate)))
		}
		fmt.Println()
	}
	for key, to := range moving { // issues not in the cache (yet)
		if kind == "" {
			fmt.Printf("%s  %s\n", dim(key), yellow("→ "+to+" ⏳"))
		}
	}
	if len(q.Failed) > 0 {
		fmt.Printf("%s ошибок в очереди: %d — %s\n", red("✗"), len(q.Failed), dim("jira q"))
	}
	stale := time.Since(cache.Updated) > 5*time.Minute
	switch {
	case cache.Updated.IsZero():
		fmt.Println(dim("кэш пуст — загружаю в фоне, повторите через несколько секунд"))
	case stale:
		fmt.Println(dim("обновлено " + ago(cache.Updated) + ", обновляю в фоне"))
	}
	if stale && !syncQueued {
		return enqueue(&Op{Kind: "sync"})
	}
	return nil
}

func containsKey(items []Item, key string) bool {
	for _, is := range items {
		if is.Key == key {
			return true
		}
	}
	return false
}

// inProgress returns cached tickets (not epics) in the "In Progress" status.
func inProgress(cache *Cache) []Item {
	var out []Item
	for _, is := range cache.Issues {
		if strings.EqualFold(is.Status, "In Progress") && !cache.isEpic(is) {
			out = append(out, is)
		}
	}
	return out
}

func currentCmd() *cobra.Command {
	var sync, verbose, long bool
	cmd := &cobra.Command{
		Use:     "current",
		Aliases: []string{"cur"},
		Short:   "Ключ тикета (не эпика) в In Progress, напр. RE-123",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := syncFirst(sync); err != nil {
				return err
			}
			issues := inProgress(loadCache())
			if len(issues) == 0 {
				fmt.Fprintln(os.Stderr, dim("нет задач в In Progress"))
			}
			for i, is := range issues {
				switch {
				case long:
					fmt.Printf("%s  %s\n", is.Key, is.Summary)
				case !verbose:
					fmt.Println(is.Key)
				default:
					if err := showIssue(is.Key, 0, i > 0); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&long, "long", "l", false, "ключ и название тикета")
	cmd.Flags().BoolVarP(&sync, "sync", "s", false, "сначала обновить кэш (ждать Jira)")
	cmd.Flags().BoolVarP(&verbose, "verbose", "v", false, "подробно, из Jira")
	return cmd
}

func epicsCmd() *cobra.Command {
	var sync bool
	cmd := &cobra.Command{
		Use:   "epics",
		Short: "Мои открытые эпики (из кэша)",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			if err := syncFirst(sync); err != nil {
				return err
			}
			epics := loadCache().Epics
			if len(epics) == 0 {
				fmt.Println(dim("на вас нет открытых эпиков (jira epics -s — обновить)"))
			}
			for _, e := range epics {
				fmt.Printf("%s  %s  %s\n", bold(fmt.Sprintf("%3d", e.ID)), dim(e.Key), e.Summary)
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&sync, "sync", "s", false, "сначала обновить кэш (ждать Jira)")
	return cmd
}

// ---- pickers --------------------------------------------------------------------

// isCurrent reports whether arg means the issue in In Progress: `jira move cur done`.
func isCurrent(arg string) bool {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "cur", "current":
		return true
	}
	return false
}

// keyArg resolves an issue argument: "cur" (the issue in In Progress), a
// number from jira list or a key.
func keyArg(arg, header string) (string, error) {
	if isCurrent(arg) {
		return currentKey(header)
	}
	return issueKey(arg), nil
}

// issueArg takes the issue from args[0] or lets me pick one.
func issueArg(args []string, header string) (string, error) {
	return issueArgFiltered(args, header, true)
}

func issueArgFiltered(args []string, header string, includeEpics bool) (string, error) {
	if len(args) > 0 {
		return keyArg(args[0], header)
	}
	if !interactive() {
		return "", errors.New("укажите задачу: номер из jira list или ключ")
	}
	options, keys := issueOptions(includeEpics)
	i, err := choose(header, options)
	if err != nil {
		return "", err
	}
	return keys[i], nil
}

func issueOptions(includeEpics bool) (options, keys []string) {
	for _, op := range loadQueue().Pending {
		if op.Kind == "create" && (includeEpics || !isEpicType(op.Issue.Type)) {
			ref := "@" + strconv.Itoa(op.ID)
			options, keys = append(options, ref+"  "+clip(op.Issue.Summary, 160)+"  (создаётся)"), append(keys, ref)
		}
	}
	cache := loadCache()
	issues := append([]Item(nil), cache.Issues...)
	sort.SliceStable(issues, func(i, j int) bool {
		return cache.columnOf(issues[i].StatusID) < cache.columnOf(issues[j].StatusID)
	})
	for _, is := range issues {
		if hidden(is) || !includeEpics && cache.isEpic(is) {
			continue
		}
		options = append(options, fmt.Sprintf("%d  %s  [%s]  %s", is.ID, is.Key, is.Status, clip(is.Summary, 160)))
		keys = append(keys, is.Key)
	}
	return options, keys
}

func askEstimate() (string, error) {
	for {
		s, err := ask("Original estimate", "30m, 2h, 1d 4h — Enter без оценки")
		if err != nil || validEstimate(s) == nil {
			return s, err
		}
		fmt.Fprintln(os.Stderr, red(validEstimate(s).Error()))
	}
}

// askVersion picks the fix version for an issue outside an epic; "" leaves
// it to the worker: the nearest open version.
func askVersion() (string, error) {
	vs := loadCache().Versions
	if len(vs) == 0 {
		fmt.Fprintln(os.Stderr, dim("версий нет в кэше (jira sync) — fix version будет ближайшая"))
		return "", nil
	}
	return chooseVersion("Fix version (задача без эпика)", vs)
}

func chooseVersion(header string, vs []Version) (string, error) {
	options := make([]string, len(vs))
	for i, v := range vs {
		options[i] = v.Name
		if v.ReleaseDate != "" {
			options[i] += "  " + v.ReleaseDate
		}
	}
	options[0] += "  (ближайшая)"
	i, err := choose(header, options)
	if err != nil {
		return "", err
	}
	return vs[i].Name, nil
}

// askEpic picks one of my epics; special options go first, after the last used epic.
func askEpic(special ...[2]string) (string, error) {
	epics, last := loadCache().Epics, lastEpic()
	if len(epics) == 0 {
		fmt.Fprintln(os.Stderr, dim("на вас нет открытых эпиков (jira epics -s) — без эпика"))
		return "", nil
	}
	var options, values []string
	for _, e := range epics {
		if e.Key == last {
			options, values = append(options, fmt.Sprintf("%d  %s  %s  (последний)", e.ID, e.Key, e.Summary)), append(values, e.Key)
		}
	}
	for _, sp := range special {
		options, values = append(options, sp[0]), append(values, sp[1])
	}
	for _, e := range epics {
		if e.Key != last {
			options, values = append(options, fmt.Sprintf("%d  %s  %s", e.ID, e.Key, e.Summary)), append(values, e.Key)
		}
	}
	i, err := choose("Эпик", options)
	if err != nil {
		return "", err
	}
	if v := values[i]; v != "" && v != noEpic {
		setLastEpic(v)
	}
	return values[i], nil
}

// ---- create / move / set / comment ----------------------------------------------

func createCmd() *cobra.Command {
	var n NewIssue
	var wait, noAsk, doSwitch bool
	cmd := &cobra.Command{
		Use:     "create [заголовок] [описание...]",
		Aliases: []string{"c", "new"},
		Short:   "Создать задачу на себя (в фоне); спросит оценку и эпик",
		Example: `  jira create "Починить логин" "После деплоя 500 на /login"
  jira create "Починить логин" -E 4h --epic 12
  jira create "Починить логин" --switch   # и сразу в In Progress
  git log -1 --format=%B | jira create "Из коммита" -d -`,
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			if n.Project = strings.ToUpper(cfg.Project); n.Project == "" {
				return errors.New("не задан default_project: jira init")
			}
			if len(args) > 0 {
				n.Summary = args[0]
				n.Description = strings.Join(append([]string{n.Description}, args[1:]...), " ")
			}
			if n.Description, err = textArg(n.Description); err != nil {
				return err
			}
			if n.Summary == "" && interactive() {
				if n.Summary, err = ask("Заголовок", "что сделать"); err == nil && n.Description == "" {
					n.Description, err = askText("Описание (пустое — как заголовок)")
				}
				if err != nil {
					return err
				}
			}
			if n.Summary = strings.TrimSpace(n.Summary); n.Summary == "" {
				return errCancelled
			}
			if err := validEstimate(n.Estimate); err != nil {
				return err
			}
			n.Epic = issueKey(n.Epic)
			if !noAsk && interactive() {
				if !cmd.Flags().Changed("estimate") {
					if n.Estimate, err = askEstimate(); err != nil {
						return err
					}
				}
				if !cmd.Flags().Changed("epic") {
					if n.Epic, err = askEpic([2]string{"— без эпика", ""}); err != nil {
						return err
					}
				}
				if n.Epic == "" && !cmd.Flags().Changed("fix-version") {
					if n.FixVersion, err = askVersion(); err != nil {
						return err
					}
				}
			}
			move := &Op{Kind: "move", Target: progressColumn, Estimate: n.Estimate, FixVersion: n.FixVersion}
			if doSwitch {
				if err := requireMoveFields(move, n.Summary, n.Project, false, createFixVersionState(&n),
					moveRequired{estimate: true, fixVersion: true}, !noAsk && interactive()); err != nil {
					return err
				}
				n.Estimate, n.FixVersion = move.Estimate, move.FixVersion
			}
			op := &Op{Kind: "create", Issue: &n}
			if err := submit(op, wait); err != nil || !doSwitch {
				return err
			}
			if !wait { // queued: the move goes after the create and finds the key by @id
				op.Key = "@" + strconv.Itoa(op.ID)
			}
			move.Key = op.Key
			return switchTo(move, wait)
		},
	}
	f := cmd.Flags()
	f.StringVarP(&n.Description, "description", "d", "", "описание ('-' — из stdin)")
	f.StringVarP(&n.Type, "type", "t", "", "тип задачи (по умолчанию Task)")
	f.StringSliceVarP(&n.Labels, "label", "l", nil, "метки")
	f.StringVarP(&n.Estimate, "estimate", "E", "", "original estimate: 30m, 2h, 1d 4h")
	f.StringVar(&n.Epic, "epic", "", "эпик: номер или ключ")
	f.StringVarP(&n.FixVersion, "fix-version", "V", "", "fix version, если без эпика (по умолчанию ближайшая)")
	f.BoolVarP(&wait, "wait", "w", false, "дождаться ответа Jira, без очереди")
	f.BoolVarP(&noAsk, "no-ask", "y", false, "не спрашивать оценку, эпик и версию")
	f.BoolVarP(&doSwitch, "switch", "S", false, "сразу взять в работу (jira switch)")
	_ = cmd.RegisterFlagCompletionFunc("epic", completeEpics)
	_ = cmd.RegisterFlagCompletionFunc("fix-version", completeVersions)
	return cmd
}

func moveCmd() *cobra.Command {
	var wait, many bool
	var comment, estimate, version string
	cmd := &cobra.Command{
		Use:     "move [задача] [колонка|статус|номер колонки]",
		Aliases: []string{"mv", "m"},
		Short:   "Перенести задачу (в фоне); без аргументов — выбор задачи и колонки",
		Example: `  jira move                  # выбрать задачу, затем колонку
  jira move 3 in progress    # по имени колонки, статуса или перехода
  jira move 3 2              # во вторую колонку доски
  jira move cur pending      # текущую задачу (jira cur)
  jira move --many           # отметить несколько задач, затем выбрать колонку
  jira move --many done -c "Готово"  # общая колонка и комментарий
  jira move 3 done -c "Выкатили"   # в закрывающую колонку — с комментарием`,
		ValidArgsFunction: completeMove,
		RunE: func(_ *cobra.Command, args []string) error {
			var keys []string
			var err error
			targetArgs := args
			if many {
				if !interactive() {
					return errors.New("--many требует терминала для выбора задач")
				}
				options, refs := issueOptions(false)
				selected, err := chooseMany("Какие задачи перенести? Пробел — отметить · Enter — готово", options)
				if err != nil {
					return err
				}
				for _, i := range selected {
					keys = append(keys, refs[i])
				}
			} else {
				key, err := issueArgFiltered(args, "Какую задачу перенести?", false)
				if err != nil {
					return err
				}
				keys = []string{key}
				targetArgs = args[min(1, len(args)):]
			}
			cache := loadCache()
			target := strings.Join(targetArgs, " ")
			if target == "" {
				if !interactive() || len(cache.Columns) == 0 {
					return errors.New("укажите колонку: jira move <задача> <колонка>")
				}
				header, cur := "Куда?", -1
				key := keys[0]
				if len(keys) > 1 {
					header = fmt.Sprintf("Куда перенести задачи (%d)?", len(keys))
				} else if is := cache.find(key); is != nil {
					header, cur = issueLabel(cache, key)+" ["+is.Status+"] — куда?", cache.columnOf(is.StatusID)
				}
				var options []string
				for i, col := range cache.Columns {
					label := fmt.Sprintf("%d  %s", i+1, col.Name)
					if i == cur {
						label += "  (сейчас здесь)"
					}
					options = append(options, label)
				}
				i, err := choose(header, options)
				if err != nil {
					return err
				}
				target = cache.Columns[i].Name
			}
			if i, err := strconv.Atoi(target); err == nil && i >= 1 && i <= len(cache.Columns) {
				target = cache.Columns[i-1].Name
			}
			label := keys[0]
			if len(keys) > 1 {
				label = fmt.Sprintf("Задачи (%d)", len(keys))
			}
			if comment, err = moveComment(cache, label, target, comment); err != nil {
				return err
			}
			var ops []*Op
			for _, key := range keys {
				op := &Op{Kind: "move", Key: key, Target: target, Comment: comment, Estimate: estimate, FixVersion: version}
				if err := prepareMove(cache, op); err != nil {
					return fmt.Errorf("%s: %w", key, err)
				}
				ops = append(ops, op)
			}
			for _, op := range ops {
				if err := submit(op, wait); err != nil {
					return fmt.Errorf("%s: %w", op.Key, err)
				}
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&wait, "wait", "w", false, "дождаться ответа Jira, без очереди")
	progressFlags(cmd, &estimate, &version)
	cmd.Flags().BoolVarP(&many, "many", "m", false, "выбрать несколько задач (Пробел — отметить, Enter — готово); аргументы — общая колонка")
	cmd.Flags().StringVarP(&comment, "comment", "c", "", "комментарий после переноса ('-' — из stdin)")
	return cmd
}

func progressFlags(cmd *cobra.Command, estimate, version *string) {
	cmd.Flags().StringVarP(estimate, "estimate", "E", "", "заполнить отсутствующую Original estimate при переходе в In Progress")
	cmd.Flags().StringVarP(version, "fix-version", "V", "", "заполнить отсутствующую Fix Version при переходе в In Progress или Assigned")
	_ = cmd.RegisterFlagCompletionFunc("fix-version", completeVersions)
}

// moveRequired lists the fields a move into a column requires: In Progress
// needs Original estimate and Fix Version, Assigned only Fix Version.
type moveRequired struct{ estimate, fixVersion bool }

const backlogVersion = "Backlog"

type fixVersionState int

const (
	fixVersionOK fixVersionState = iota
	fixVersionMissing
	fixVersionBacklog
)

func isBacklogVersion(v string) bool {
	return strings.EqualFold(strings.TrimSpace(v), backlogVersion)
}

func validFixVersion(v string) bool {
	return v != "" && !isBacklogVersion(v)
}

func issueFixVersionState(vs []Version) fixVersionState {
	if len(vs) == 0 {
		return fixVersionMissing
	}
	for _, v := range vs {
		if isBacklogVersion(v.Name) {
			return fixVersionBacklog
		}
	}
	return fixVersionOK
}

// createFixVersionState: an issue outside an epic gets its fix version from
// NewIssue.FixVersion (or the nearest one), an issue in an epic does not.
func createFixVersionState(n *NewIssue) fixVersionState {
	if n.Epic != "" || n.FixVersion == "" {
		return fixVersionMissing
	}
	if isBacklogVersion(n.FixVersion) {
		return fixVersionBacklog
	}
	return fixVersionOK
}

func nonBacklogVersions(vs []Version) []Version {
	out := make([]Version, 0, len(vs))
	for _, v := range vs {
		if !isBacklogVersion(v.Name) {
			out = append(out, v)
		}
	}
	return out
}

func (r *moveRequired) add(o moveRequired) {
	r.estimate = r.estimate || o.estimate
	r.fixVersion = r.fixVersion || o.fixVersion
}

func requiredForStatus(cache *Cache, status Status) moveRequired {
	if progressStatus(cache, status) {
		return moveRequired{estimate: true, fixVersion: true}
	}
	if assignedStatus(cache, status) {
		return moveRequired{fixVersion: true}
	}
	return moveRequired{}
}

// requiredForTarget recognizes columns and statuses named directly in target,
// before the issue transitions are read.
func requiredForTarget(cache *Cache, target string) moveRequired {
	var req moveRequired
	col := cache.columnIndex(target)
	if pc := cache.columnIndex(progressColumn); strings.EqualFold(target, progressColumn) || col >= 0 && col == pc {
		req.add(moveRequired{estimate: true, fixVersion: true})
	}
	if ac := cache.columnIndex(assignedColumn); strings.EqualFold(target, assignedColumn) || col >= 0 && col == ac {
		req.add(moveRequired{fixVersion: true})
	}
	return req
}

func requireMoveFields(op *Op, label, project string, hasEstimate bool, version fixVersionState, req moveRequired, prompt bool) error {
	op.Estimate = strings.TrimSpace(op.Estimate)
	op.FixVersion = strings.TrimSpace(op.FixVersion)
	if req.estimate {
		if !hasEstimate && op.Estimate == "" && prompt {
			var err error
			op.Estimate, err = ask(label+" — Original estimate (обязательно)", "30m, 2h, 1d 4h")
			if err != nil {
				return err
			}
		}
		if !hasEstimate && op.Estimate == "" {
			return errors.New("для In Progress укажите Original estimate (--estimate)")
		}
		if err := validEstimate(op.Estimate); err != nil {
			return err
		}
	}
	if req.fixVersion {
		need := version != fixVersionOK
		if need && !validFixVersion(op.FixVersion) && prompt {
			c, err := newClient()
			if err != nil {
				return err
			}
			vs, err := c.versions(project)
			if err != nil {
				return err
			}
			vs = nonBacklogVersions(vs)
			if len(vs) == 0 {
				return fmt.Errorf("в проекте %s нет открытых версий, укажите --fix-version", project)
			}
			header := label + " — Fix Version (обязательно)"
			if version == fixVersionBacklog || isBacklogVersion(op.FixVersion) {
				header = label + " — заменить Fix Version Backlog (обязательно)"
			}
			op.FixVersion, err = chooseVersion(header, vs)
			if err != nil {
				return err
			}
		}
		if need && !validFixVersion(op.FixVersion) {
			column := assignedColumn
			if req.estimate {
				column = progressColumn
			}
			switch {
			case isBacklogVersion(op.FixVersion):
				return fmt.Errorf("для %s Fix Version не может быть Backlog — укажите другую (--fix-version)", column)
			case version == fixVersionBacklog:
				return fmt.Errorf("для %s замените Fix Version Backlog на другую (--fix-version)", column)
			default:
				return fmt.Errorf("для %s укажите Fix Version (--fix-version)", column)
			}
		}
	}
	return nil
}

func prepareMove(cache *Cache, op *Op) error {
	req := requiredForTarget(cache, op.Target)
	targetColumn := cache.columnIndex(op.Target)
	if strings.HasPrefix(op.Key, "@") {
		for _, pending := range loadQueue().Pending {
			if pending.Kind == "create" && op.Key == "@"+strconv.Itoa(pending.ID) {
				if !req.estimate && !req.fixVersion {
					return nil
				}
				n := pending.Issue
				return requireMoveFields(op, issueLabel(cache, op.Key), n.Project,
					n.Estimate != "", createFixVersionState(n), req, interactive())
			}
		}
	}
	key, err := resolveRef(op.Key)
	if err != nil {
		return err
	}
	c, err := newClient()
	if err != nil {
		return err
	}
	ts, err := c.transitions(key)
	if err != nil {
		return err
	}
	if t := findTransition(ts, op.Target); t != nil {
		req = requiredForStatus(cache, t.To)
	} else if targetColumn >= 0 {
		is, err := c.issue(key, "status")
		if err != nil {
			return err
		}
		cur := cache.columnOf(is.status().ID)
		if cur == targetColumn {
			req = moveRequired{}
		} else if step := nextStep(ts, cache, cur, targetColumn); step != nil {
			req.add(requiredForStatus(cache, step.To))
		}
	}
	if !req.estimate && !req.fixVersion {
		return nil
	}
	var issueFields []string
	if req.estimate {
		issueFields = append(issueFields, "timeoriginalestimate")
	}
	if req.fixVersion {
		issueFields = append(issueFields, "fixVersions")
	}
	is, err := c.issue(key, issueFields...)
	if err != nil {
		return err
	}
	project, _, _ := strings.Cut(key, "-")
	return requireMoveFields(op, issueLabel(cache, key), project,
		is.Fields.TimeOriginalEstimate != nil, issueFixVersionState(is.Fields.FixVersions), req, interactive())
}

// moveComment reads the -c text ('-' = stdin); a move into a closing column
// requires one, asked for when interactive.
func moveComment(cache *Cache, key, target, comment string) (string, error) {
	comment, err := textArg(comment)
	if err != nil || comment != "" || !cache.closing(target) {
		return comment, err
	}
	if !interactive() {
		return "", fmt.Errorf("перенос в «%s» требует комментария: -c \"что сделано\"", target)
	}
	if comment, err = askText(issueLabel(cache, key) + " → " + target + ": комментарий обязателен (что сделано)"); err != nil {
		return "", err
	}
	if comment == "" {
		return "", errors.New("без комментария перенос в «" + target + "» отменён")
	}
	return comment, nil
}

// Board columns used by switch and done.
const (
	pendingColumn  = "Pending"
	assignedColumn = "Assigned"
	progressColumn = "In Progress"
	doneColumn     = "Done"
)

// switchTo puts key into In Progress; whatever else is there goes to Pending.
func switchTo(op *Op, wait bool) error {
	key := op.Key
	cur := inProgress(loadCache())
	for _, is := range cur {
		if is.Key != key {
			if err := submit(&Op{Kind: "move", Key: is.Key, Target: pendingColumn}, wait); err != nil {
				return err
			}
		}
	}
	if containsKey(cur, key) {
		fmt.Println(dim(issueLabel(loadCache(), key) + " уже в " + progressColumn))
		return nil
	}
	return submit(op, wait)
}

func switchCmd() *cobra.Command {
	var wait bool
	var estimate, version string
	cmd := &cobra.Command{
		Use:     "switch [задача]",
		Aliases: []string{"sw"},
		Short:   "Взять задачу в работу (In Progress), текущую — в Pending (в фоне)",
		Example: `  jira switch          # выбрать задачу
  jira switch 3
  jira switch 48268    # RE-48268`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeIssues,
		RunE: func(_ *cobra.Command, args []string) error {
			key, err := issueArg(args, "Какую задачу взять в работу?")
			if err != nil {
				return err
			}
			op := &Op{Kind: "move", Key: key, Target: progressColumn, Estimate: estimate, FixVersion: version}
			if !containsKey(inProgress(loadCache()), key) {
				if err := prepareMove(loadCache(), op); err != nil {
					return fmt.Errorf("%s: %w", key, err)
				}
			}
			return switchTo(op, wait)
		},
	}
	progressFlags(cmd, &estimate, &version)
	cmd.Flags().BoolVarP(&wait, "wait", "w", false, "дождаться ответа Jira, без очереди")
	return cmd
}

// currentKey returns the issue in In Progress, asking when there are several.
func currentKey(header string) (string, error) {
	cur := inProgress(loadCache())
	switch {
	case len(cur) == 0:
		return "", errors.New("нет задач в " + progressColumn + ": укажите задачу")
	case len(cur) == 1:
		return cur[0].Key, nil
	case !interactive():
		return "", errors.New("в " + progressColumn + " несколько задач: укажите задачу")
	}
	options := make([]string, len(cur))
	for i, is := range cur {
		options[i] = fmt.Sprintf("%d  %s  %s", is.ID, is.Key, is.Summary)
	}
	i, err := choose(header, options)
	if err != nil {
		return "", err
	}
	return cur[i].Key, nil
}

func doneCmd() *cobra.Command {
	var wait bool
	var comment string
	cmd := &cobra.Command{
		Use:   "done [задача]",
		Short: "Перенести задачу (по умолчанию текущую из In Progress) в Done с комментарием (в фоне)",
		Example: `  jira done -c "Выкатили"     # текущую задачу (jira cur)
  jira done                   # спросит комментарий
  jira done 3 -c -            # комментарий из stdin`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeIssues,
		RunE: func(_ *cobra.Command, args []string) error {
			arg := "cur"
			if len(args) > 0 {
				arg = args[0]
			}
			key, err := keyArg(arg, "Какую задачу закрыть?")
			if err != nil {
				return err
			}
			if comment, err = moveComment(loadCache(), key, doneColumn, comment); err != nil {
				return err
			}
			return submit(&Op{Kind: "move", Key: key, Target: doneColumn, Comment: comment}, wait)
		},
	}
	cmd.Flags().BoolVarP(&wait, "wait", "w", false, "дождаться ответа Jira, без очереди")
	cmd.Flags().StringVarP(&comment, "comment", "c", "", "комментарий: что сделано ('-' — из stdin)")
	return cmd
}

func setCmd() *cobra.Command {
	var op = Op{Kind: "set"}
	var wait bool
	cmd := &cobra.Command{
		Use:               "set [задача]",
		Short:             "Задать оценку, эпик, fix version задаче (в фоне); без флагов — спросит",
		Example:           "  jira set 3 -E 4h --epic 12\n  jira set 3 --epic none   # убрать из эпика, fix version — ближайшая\n  jira set 3 -V 2.4.0",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeIssues,
		RunE: func(cmd *cobra.Command, args []string) (err error) {
			if op.Key, err = issueArg(args, "Какой задаче задать оценку/эпик?"); err != nil {
				return err
			}
			if err := validEstimate(op.Estimate); err != nil {
				return err
			}
			if op.Epic != noEpic {
				op.Epic = issueKey(op.Epic)
			}
			flags := cmd.Flags()
			if !flags.Changed("estimate") && !flags.Changed("epic") && !flags.Changed("fix-version") {
				if !interactive() {
					return errors.New("укажите -E, --epic и/или -V")
				}
				if op.Estimate, err = askEstimate(); err != nil {
					return err
				}
				if op.Epic, err = askEpic([2]string{"— не менять", ""}, [2]string{"— убрать из эпика", noEpic}); err != nil {
					return err
				}
			}
			if op.Epic == noEpic && !flags.Changed("fix-version") && interactive() {
				if op.FixVersion, err = askVersion(); err != nil {
					return err
				}
			}
			if op.Estimate == "" && op.Epic == "" && op.FixVersion == "" {
				fmt.Println(dim("нечего менять"))
				return nil
			}
			return submit(&op, wait)
		},
	}
	cmd.Flags().StringVarP(&op.Estimate, "estimate", "E", "", "original estimate: 30m, 2h, 1d 4h")
	cmd.Flags().StringVar(&op.Epic, "epic", "", "эпик: номер или ключ, none — убрать (и задать fix version)")
	cmd.Flags().StringVarP(&op.FixVersion, "fix-version", "V", "", "fix version (с --epic none по умолчанию ближайшая)")
	_ = cmd.RegisterFlagCompletionFunc("fix-version", completeVersions)
	cmd.Flags().BoolVarP(&wait, "wait", "w", false, "дождаться ответа Jira, без очереди")
	_ = cmd.RegisterFlagCompletionFunc("epic", completeEpics)
	return cmd
}

func commentCmd() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:               "comment [задача] [текст...]",
		Aliases:           []string{"cm"},
		Short:             "Добавить комментарий (в фоне); текст из аргументов, stdin ('-') или gum",
		ValidArgsFunction: completeIssues,
		RunE: func(_ *cobra.Command, args []string) error {
			key, err := issueArg(args, "Какую задачу прокомментировать?")
			if err != nil {
				return err
			}
			text, err := textArg(args[min(1, len(args)):]...)
			if err == nil && text == "" {
				if !interactive() {
					return errors.New("нет текста: jira comment <задача> \"текст\"")
				}
				text, err = askText("Комментарий к " + issueLabel(loadCache(), key))
			}
			if err != nil {
				return err
			}
			if text == "" {
				return errCancelled
			}
			return submit(&Op{Kind: "comment", Key: key, Comment: text}, wait)
		},
	}
	cmd.Flags().BoolVarP(&wait, "wait", "w", false, "дождаться ответа Jira, без очереди")
	return cmd
}

// ---- view -----------------------------------------------------------------------

func viewCmd() *cobra.Command {
	var comments int
	var web bool
	cmd := &cobra.Command{
		Use:               "view [задача]",
		Aliases:           []string{"v", "show", "open", "o"},
		Short:             "Показать задачу из Jira: поля, описание, комментарии (--web — в браузере)",
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeIssues,
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := issueArg(args, "Какую задачу показать?")
			if err == nil {
				key, err = resolveRef(key)
			}
			if err != nil {
				return err
			}
			if web || cmd.CalledAs() == "open" || cmd.CalledAs() == "o" {
				cfg, _ := loadConfig()
				return exec.Command("xdg-open", cfg.URL+"/browse/"+key).Start()
			}
			return showIssue(key, comments, false)
		},
	}
	cmd.Flags().IntVarP(&comments, "comments", "n", 5, "сколько последних комментариев (-1 — все)")
	cmd.Flags().BoolVar(&web, "web", false, "открыть в браузере (= jira open)")
	return cmd
}

func showIssue(key string, comments int, gap bool) error {
	c, err := newClient()
	if err != nil {
		return err
	}
	is, err := c.issue(key, "summary", "description", "status", "assignee", "reporter", "priority",
		"issuetype", "labels", "created", "updated", "comment")
	if err != nil {
		return err
	}
	if gap {
		fmt.Println()
	}
	f := &is.Fields
	fmt.Println(bold(is.Key + "  " + f.Summary))
	st := is.status()
	for _, r := range [][2]string{
		{"Статус", statusPaint(st.Name, st.StatusCategory.Key)}, {"Тип", f.IssueType.String()},
		{"Приоритет", f.Priority.String()}, {"Исполнитель", f.Assignee.String()}, {"Автор", f.Reporter.String()},
		{"Метки", strings.Join(f.Labels, ", ")}, {"Создана", shortDate(f.Created)},
		{"Обновлена", shortDate(f.Updated)}, {"Ссылка", dim(c.URL + "/browse/" + is.Key)},
	} {
		if r[1] != "" {
			fmt.Printf("  %-12s %s\n", dim(r[0]), r[1])
		}
	}
	if f.Description != "" {
		fmt.Println("\n" + indent(f.Description))
	}
	if f.Comment == nil || len(f.Comment.Comments) == 0 || comments == 0 {
		return nil
	}
	list := f.Comment.Comments
	if comments > 0 && len(list) > comments {
		list = list[len(list)-comments:]
	}
	fmt.Println(dim(fmt.Sprintf("\nКомментарии: %d из %d", len(list), max(f.Comment.Total, len(list)))))
	for _, cm := range list {
		fmt.Printf("\n  %s  %s\n%s\n", bold(cm.Author.String()), dim(shortDate(cm.Created)), indent(cm.Body))
	}
	return nil
}

func indent(s string) string { return "  " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n  ") }

// ---- queue / sync / init --------------------------------------------------------

func queueCmd() *cobra.Command {
	var last int
	cmd := &cobra.Command{
		Use:     "queue",
		Aliases: []string{"q"},
		Short:   "Очередь: что ждёт отправки, что упало, что сделано",
		Args:    cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			q, done := loadQueue(), doneLog()
			w := table()
			for _, d := range done[max(0, len(done)-last):] {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", green("✓"), dim("@"+strconv.Itoa(d.ID)), d.What, bold(d.Result), dim(ago(d.Time)))
				if d.Warn != "" {
					fmt.Fprintf(w, "\t\t%s\t\t\n", yellow("⚠ "+d.Warn))
				}
			}
			for _, op := range q.Failed {
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t\n", red("✗"), dim("@"+strconv.Itoa(op.ID)), op, red(op.Error))
			}
			for _, op := range q.Pending {
				if op.Kind != "sync" {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t\n", yellow("⏳"), dim("@"+strconv.Itoa(op.ID)), op, dim(op.Error))
				}
			}
			w.Flush()
			if len(q.Failed) > 0 {
				fmt.Println(dim("jira q retry [id…] — повторить, jira q drop [id…] — убрать (без id — все упавшие)"))
			}
			if l, err := lock("worker.lock", false); err == nil && len(q.Pending) > 0 {
				l.Close()
				fmt.Println(dim("обработчик не запущен (Jira была недоступна?) — jira q run"))
			} else if err == nil {
				l.Close()
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&last, "last", "n", 15, "сколько последних выполненных показать")
	// moveFailed takes failed ops (all, or by id) out of Failed, back to Pending if retry.
	moveFailed := func(args []string, retry bool) (n int, err error) {
		ids := map[int]bool{}
		for _, a := range args {
			id, err := strconv.Atoi(strings.TrimPrefix(a, "@"))
			if err != nil {
				return 0, fmt.Errorf("неверный id %q", a)
			}
			ids[id] = true
		}
		return n, updateQueue(func(q *Queue) {
			var keep []*Op
			for _, op := range q.Failed {
				if len(ids) > 0 && !ids[op.ID] {
					keep = append(keep, op)
					continue
				}
				if n++; retry {
					op.Error = ""
					q.Pending = append(q.Pending, op)
				}
			}
			q.Failed = keep
		})
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "run",
		Short: "Запустить обработку очереди",
		RunE:  func(*cobra.Command, []string) error { return spawnWorker() },
	}, &cobra.Command{
		Use:   "retry [id…]",
		Short: "Вернуть упавшие операции в очередь (все, если id не указаны)",
		RunE: func(_ *cobra.Command, args []string) error {
			n, err := moveFailed(args, true)
			if err != nil {
				return err
			}
			fmt.Println("в очередь возвращено:", n)
			return spawnWorker()
		},
	}, &cobra.Command{
		Use:   "drop [id…]",
		Short: "Убрать упавшие операции (все, если id не указаны)",
		RunE: func(_ *cobra.Command, args []string) error {
			n, err := moveFailed(args, false)
			fmt.Println("убрано:", n)
			return err
		},
	})
	return cmd
}

func syncCmd() *cobra.Command {
	var wait bool
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Обновить кэш задач и доски (в фоне)",
		Args:  cobra.NoArgs,
		RunE:  func(*cobra.Command, []string) error { return submit(&Op{Kind: "sync"}, wait) },
	}
	cmd.Flags().BoolVarP(&wait, "wait", "w", false, "дождаться")
	return cmd
}

func initCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Настроить подключение к Jira",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			cfg, err := loadConfig()
			if err != nil {
				return err
			}
			for _, f := range []struct {
				title string
				value *string
				extra []string
			}{
				{"URL Jira", &cfg.URL, nil},
				{"Personal Access Token (Enter — оставить текущий)", &cfg.Token, []string{"--password"}},
				{"Проект по умолчанию, например RE", &cfg.Project, nil},
				{"Доска по умолчанию (id, необязательно)", &cfg.Board, nil},
			} {
				args := append([]string{"input", "--header", f.title}, f.extra...)
				if f.extra == nil {
					args = append(args, "--value", *f.value)
				}
				v, err := gum("", args...)
				if err != nil {
					return err
				}
				if v != "" || f.extra == nil {
					*f.value = v
				}
			}
			cfg.URL = strings.TrimRight(cfg.URL, "/")
			c := &Client{Config: cfg}
			me, err := c.myself()
			if err != nil {
				return fmt.Errorf("проверка не прошла, не сохранено: %w", err)
			}
			fmt.Println(green("✓ Подключено как " + me.String()))
			return writeJSON(configPath(), cfg)
		},
	}
}

// ---- completion (from the cache) ------------------------------------------------

func completions(items []Item) []string {
	var out []string
	for _, is := range items {
		out = append(out, fmt.Sprintf("%d\t%s · %s · %s", is.ID, is.Key, is.Status, is.Summary))
	}
	return out
}

func completeIssues(cmd *cobra.Command, args []string, s string) ([]string, cobra.ShellCompDirective) {
	return completeIssuesFiltered(cmd, args, s, true)
}

func completeIssuesFiltered(_ *cobra.Command, args []string, _ string, includeEpics bool) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	cache := loadCache()
	var open []Item
	for _, is := range cache.Issues {
		if !hidden(is) && (includeEpics || !cache.isEpic(is)) {
			open = append(open, is)
		}
	}
	return append([]string{"cur\tтекущая задача из In Progress"}, completions(open)...), cobra.ShellCompDirectiveNoFileComp
}

func completeEpics(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return completions(loadCache().Epics), cobra.ShellCompDirectiveNoFileComp
}

func completeVersions(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	var out []string
	for _, v := range loadCache().Versions {
		out = append(out, v.Name+"\t"+cmp.Or(v.ReleaseDate, "без даты"))
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func completeMove(cmd *cobra.Command, args []string, s string) ([]string, cobra.ShellCompDirective) {
	many, _ := cmd.Flags().GetBool("many")
	if !many && len(args) != 1 {
		return completeIssuesFiltered(cmd, args, s, false)
	}
	var out []string
	for i, col := range loadCache().Columns {
		out = append(out, col.Name+"\tколонка "+strconv.Itoa(i+1))
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

type boardCell struct {
	plain, colored, summary, category string
	estimate                          int
}

// termWidth: $COLUMNS, else the real terminal size, else 100.
func termWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n > 0 {
		return n
	}
	var ws struct{ Row, Col, X, Y uint16 }
	for _, f := range []*os.File{os.Stdout, os.Stderr, os.Stdin} {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&ws))); e == 0 && ws.Col > 0 {
			return int(ws.Col)
		}
	}
	return 100
}

func padTo(plain, colored string, w int) string {
	if n := len([]rune(plain)); n < w {
		return colored + strings.Repeat(" ", w-n)
	}
	return colored
}

// printBoard prints non-empty board columns side by side; each column is only

// as wide as its content and everything is squeezed into the terminal width.
func printBoard(cache *Cache, byCol map[int][]boardCell) {
	var idx []int
	for i := range byCol {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	if len(idx) == 0 {
		return
	}
	title := func(i int) string {
		name := "Other"
		if i >= 0 && i < len(cache.Columns) {
			name = cache.Columns[i].Name
		}
		return fmt.Sprintf("%s (%d)", name, len(byCol[i]))
	}
	colEstimate := func(i int) (total int) {
		for _, c := range byCol[i] {
			total += c.estimate
		}
		return total
	}
	hasEstimates := false
	for _, i := range idx {
		if colEstimate(i) > 0 {
			hasEstimates = true
		}
	}
	const gap, maxW, minW = 3, 40, 14
	widths := make([]int, len(idx))
	total := gap * (len(idx) - 1)
	for k, i := range idx {
		wd := len([]rune(title(i)))
		if est := colEstimate(i); est > 0 {
			wd = max(wd, len([]rune(formatDuration(est))))
		}
		for _, c := range byCol[i] {
			wd = max(wd, len([]rune(c.plain)), len([]rune(clip(c.summary, maxW))))
		}
		widths[k] = min(wd, maxW)
		total += widths[k]
	}
	avail := termWidth() - 1
	for total > avail { // shave the widest column until it fits
		w := 0
		for k := range widths {
			if widths[k] > widths[w] {
				w = k
			}
		}
		if widths[w] <= minW {
			break
		}
		widths[w]--
		total--
	}
	rows := 0
	for _, i := range idx {
		rows = max(rows, len(byCol[i]))
	}
	sep := strings.Repeat(" ", gap)
	line := func(f func(k, i int) (string, string)) {
		parts := make([]string, len(idx))
		for k, i := range idx {
			plain, colored := f(k, i)
			parts[k] = padTo(plain, colored, widths[k])
		}
		fmt.Println(strings.TrimRight(strings.Join(parts, sep), " "))
	}
	line(func(k, i int) (string, string) {
		t := clip(title(i), widths[k])
		return t, bold(statusPaint(t, byCol[i][0].category))
	})
	if hasEstimates {
		line(func(k, i int) (string, string) {
			est := colEstimate(i)
			if est == 0 {
				return "", ""
			}
			t := clip(formatDuration(est), widths[k])
			return t, blue(t)
		})
	}
	line(func(k, _ int) (string, string) {
		r := strings.Repeat("─", widths[k])
		return r, dim(r)
	})
	for r := 0; r < rows; r++ {
		if r > 0 {
			line(func(int, int) (string, string) { return "", "" })
		}
		line(func(k, i int) (string, string) {
			if r >= len(byCol[i]) {
				return "", ""
			}
			c := byCol[i][r]
			if len([]rune(c.plain)) > widths[k] {
				return clip(c.plain, widths[k]), dim(clip(c.plain, widths[k]))
			}
			return c.plain, c.colored
		})
		line(func(k, i int) (string, string) {
			if r >= len(byCol[i]) {
				return "", ""
			}
			t := clip(byCol[i][r].summary, widths[k])
			return t, t
		})
	}
}
