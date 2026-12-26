package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/anbarsaleem/jellyttl/internal/app"
	"github.com/anbarsaleem/jellyttl/internal/core"
	"github.com/anbarsaleem/jellyttl/internal/policy"
	"github.com/anbarsaleem/jellyttl/internal/ttl"
)

func userCommands(deps *Deps) []*cobra.Command {
	u := userCLI{deps}
	return []*cobra.Command{
		u.create(), u.list(), u.show(), u.extend(), u.unlock(), u.signOut(), u.revoke(), u.libraries(), u.presets(),
	}
}

type userCLI struct{ *Deps }

// userFlags are the flags that every command with a server has.
type userFlags struct {
	server string
	json   bool
}

func (f *userFlags) add(cmd *cobra.Command) {
	serverFlag(cmd, &f.server)
	cmd.Flags().BoolVar(&f.json, "json", false, "print JSON")
}

func (u userCLI) service(ctx context.Context, f userFlags) (*app.Service, error) {
	conn, err := connect(ctx, u.Deps, f.server)
	if err != nil {
		return nil, err
	}
	s := app.New(conn, u.Clock)
	s.OnProgress = func(text string) { u.note("%s...", text) }
	return s, nil
}

// note prints progress. Failing to print it is no reason to stop.
func (u userCLI) note(format string, args ...any) {
	_, _ = fmt.Fprintln(u.Err, core.SanitizeTextLimit(fmt.Sprintf(format, args...), maxErrorText))
}

func (u userCLI) warn(warnings []string) {
	for _, w := range warnings {
		u.note("Warning: %s", w)
	}
}

// userInput makes mistakes in the arguments exit with ExitUsage.
func userInput(err error) error {
	if _, ok := errors.AsType[app.InputError](err); ok {
		return usageError{err}
	}
	return err
}

type limitFlags struct{ ttl, until, maximum string }

func (l *limitFlags) add(cmd *cobra.Command, ttlHelp string) {
	cmd.Flags().StringVar(&l.ttl, "ttl", "", ttlHelp)
	cmd.Flags().StringVar(&l.until, "until", "", `end time, such as "2030-01-31 18:00", or a date for the end of that day`)
	cmd.Flags().StringVar(&l.maximum, "max-ttl", "", "longest time from now to accept (default "+ttl.Format(ttl.DefaultMaximum)+")")
}

func (u userCLI) limit(l limitFlags) (app.TimeLimit, error) {
	if (l.ttl == "") == (l.until == "") {
		return app.TimeLimit{}, usageError{errors.New("give a time limit with either --ttl or --until")}
	}
	return app.TimeLimit{TTL: l.ttl, Until: l.until, Maximum: l.maximum, Location: u.Clock.Now().Location()}, nil
}

func (u userCLI) create() *cobra.Command {
	var (
		flags    userFlags
		limit    limitFlags
		req      app.CreateRequest
		onExpiry string
	)
	cmd := &cobra.Command{
		Use:   "create NAME (--ttl DURATION | --until TIME)",
		Short: "Create a temporary user",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			if req.Limit, err = u.limit(limit); err != nil {
				return err
			}
			if cmd.Flags().Changed("max-sessions") && req.MaxSessions < 1 {
				return usageError{errors.New("--max-sessions must be at least 1")}
			}
			req.Name, req.OnExpiry = args[0], core.ExpiryAction(onExpiry)
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			created, err := s.Create(cmd.Context(), req)
			if err != nil {
				return userInput(err)
			}
			if app.LocalAddress(created.Address) {
				created.Warnings = append(created.Warnings, "guests outside this network probably cannot use this address. "+
					"If the server has a public one, save it with \"jellyttl server add NAME --url URL\" and create guests with --server NAME")
			}
			u.warn(created.Warnings)
			if flags.json {
				err = u.printJSON(createdToJSON(created))
			} else {
				err = u.printCreated(created)
			}
			if err != nil && !created.DryRun {
				return fmt.Errorf("user %s (ID %s) was created, but its password could not be shown: run \"jellyttl revoke %s\" and create it again: %w",
					core.SanitizeText(created.Guest.Name), created.Guest.ID, created.Guest.ID, err)
			}
			return err
		},
	}
	flags.add(cmd)
	limit.add(cmd, "how long the user lasts, such as 12h, 3d or 1w2d")
	f := cmd.Flags()
	f.StringVar(&req.Preset, "preset", policy.DefaultPreset, `permission preset, see "jellyttl presets"`)
	// An array and not a slice, because a library name may contain a comma.
	f.StringArrayVar(&req.Libraries, "library", nil, "library name or ID the user may see, repeatable (default all)")
	f.StringSliceVar(&req.Allow, "allow", nil, "permission to add to the preset, repeatable")
	f.StringSliceVar(&req.Deny, "deny", nil, "permission to take away, repeatable")
	f.IntVar(&req.MaxSessions, "max-sessions", 0, "devices that may be signed in at once (default from the preset)")
	f.StringVar(&onExpiry, "on-expiry", string(core.ActionDelete), "what happens when the time runs out: delete or disable")
	f.BoolVar(&req.SkipHealthCheck, "skip-health-check", false, "do not check that the background service is running")
	f.BoolVar(&req.DryRun, "dry-run", false, "check everything but change nothing")
	return cmd
}

func (u userCLI) printCreated(c app.Created) error {
	var b strings.Builder
	if c.DryRun {
		fmt.Fprintf(&b, "Dry run: nothing was changed. This user would be created:\n\n")
		u.writeGuest(&b, c.Guest)
		return u.print(b.String())
	}
	u.note("Created user %q (ID %s). The password is shown only once. Card for the guest:", core.SanitizeText(c.Guest.Name), c.Guest.ID)
	fmt.Fprintf(&b, "Address:   %s\n", core.SanitizeText(c.Address))
	fmt.Fprintf(&b, "User name: %s\n", core.SanitizeText(c.Guest.Name))
	fmt.Fprintf(&b, "Password:  %s\n", c.Password.Reveal())
	fmt.Fprintf(&b, "Expires:   %s\n", u.localTime(c.Guest.Expires))
	return u.print(b.String())
}

func (u userCLI) list() *cobra.Command {
	var flags userFlags
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List temporary users",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			guests, err := s.List(cmd.Context())
			if err != nil {
				return err
			}
			if flags.json {
				list := make([]guestJSON, 0, len(guests))
				for _, g := range guests {
					list = append(list, guestToJSON(g))
				}
				return u.printJSON(list)
			}
			if len(guests) == 0 {
				u.note("There are no temporary users.")
				return nil
			}
			rows := [][]string{{"NAME", "ID", "STATUS", "EXPIRES", "LEFT", "THEN", "LAST ACTIVITY", "PLAYING"}}
			for _, g := range guests {
				expires, left, then := "unknown", "unknown", "nothing"
				if !g.Expires.IsZero() {
					expires, left, then = u.localTime(g.Expires), ttl.Format(g.Left), string(g.OnExpiry)
				}
				rows = append(rows, []string{g.Name, g.ID, guestStatus(g), expires, left, then, u.localTime(g.LastActivity), playing(g)})
			}
			if err := u.printTable(rows); err != nil {
				return err
			}
			u.note(`Run "jellyttl show USER" for a user's permissions and devices.`)
			return nil
		},
	}
	flags.add(cmd)
	return cmd
}

func (u userCLI) show() *cobra.Command {
	var flags userFlags
	cmd := &cobra.Command{
		Use:   "show USER",
		Short: "Show one temporary user",
		Long:  "Show one temporary user, given by name or ID.",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			g, err := s.Show(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if flags.json {
				return u.printJSON(guestToJSON(g))
			}
			var b strings.Builder
			u.writeGuest(&b, g)
			return u.print(b.String())
		},
	}
	flags.add(cmd)
	return cmd
}

func (u userCLI) extend() *cobra.Command {
	var (
		flags userFlags
		limit limitFlags
	)
	cmd := &cobra.Command{
		Use:   "extend USER (--ttl DURATION | --until TIME)",
		Short: "Change when a temporary user expires",
		Long: "Change when a temporary user, given by name or ID, expires.\n\n" +
			"--ttl adds to the current expiry, or to now if that has passed. --until sets the\n" +
			"time and may also shorten it. An expired, disabled user is enabled again.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			when, err := u.limit(limit)
			if err != nil {
				return err
			}
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			e, err := s.Extend(cmd.Context(), args[0], when)
			if err != nil {
				return userInput(err)
			}
			u.warn(e.Warnings)
			if e.StillDisabled {
				u.warn([]string{stillDisabled(e.Guest)})
			}
			if flags.json {
				return u.printJSON(extendedJSON{guestToJSON(e.Guest), jsonTime(e.Previous), e.Enabled, e.StillDisabled, nonNil(e.Warnings)})
			}
			text := fmt.Sprintf("User %s (ID %s) now expires %s, in %s.\n", core.SanitizeText(e.Guest.Name), e.Guest.ID,
				u.localTime(e.Guest.Expires), ttl.Format(e.Guest.Left))
			if e.Enabled {
				text += "The user had expired and can sign in again.\n"
			}
			return u.print(text)
		},
	}
	flags.add(cmd)
	limit.add(cmd, "how much time to add, such as 12h, 3d or 1w2d")
	return cmd
}

func stillDisabled(g app.Guest) string {
	if g.Locked {
		return "the user is still locked after too many wrong passwords, see \"jellyttl unlock\""
	}
	return "the user is still disabled: an administrator probably did that before its time ran out, or signing out its devices was interrupted, see \"jellyttl unlock\""
}

func (u userCLI) unlock() *cobra.Command {
	var (
		flags       userFlags
		yes, byHand bool
	)
	cmd := &cobra.Command{
		Use:   "unlock USER",
		Short: "Let a temporary user in again after too many wrong passwords",
		Long: "Unlock a temporary user, given by name or ID, that Jellyfin has disabled after too\n" +
			"many wrong passwords. The password and the expiry stay as they are.\n\n" +
			"jellyttl recognises a lockout by the number of wrong passwords that Jellyfin has\n" +
			"counted. In rare cases an administrator disabled such a user on purpose, so this\n" +
			"asks first. With --yes it does not ask, and refuses a user that was disabled for\n" +
			"another reason unless you add --by-hand.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := u.canConfirm(yes); err != nil {
				return err
			}
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			user := args[0]
			if !yes {
				g, err := s.Show(cmd.Context(), user)
				if err != nil {
					return err
				}
				if err := app.CheckUnlock(g); err != nil {
					return err
				}
				text := fmt.Sprintf("%s\nUnlock user %s (ID %s)?\n", app.WhyDisabled(g), core.SanitizeText(g.Name), g.ID)
				if err := u.confirm(cmd.Context(), text); err != nil {
					return err
				}
				user, byHand = g.ID, !g.Locked // Exactly what was confirmed.
			}
			r, err := s.Unlock(cmd.Context(), user, byHand)
			if refused, ok := errors.AsType[app.RefusedError](err); ok && refused.ByHand {
				return fmt.Errorf("%w: use --by-hand to enable it anyway", err)
			}
			if err != nil {
				return err
			}
			if flags.json {
				return u.printJSON(unlockedJSON{guestToJSON(r.Guest), r.WasLocked})
			}
			return u.print(fmt.Sprintf("User %s (ID %s) can sign in again until %s.\n",
				core.SanitizeText(r.Guest.Name), r.Guest.ID, u.localTime(r.Guest.Expires)))
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	cmd.Flags().BoolVar(&byHand, "by-hand", false, "with --yes, also enable a user that was not locked by wrong passwords")
	return cmd
}

func (u userCLI) signOut() *cobra.Command {
	var (
		flags userFlags
		yes   bool
	)
	cmd := &cobra.Command{
		Use:   "sign-out USER",
		Short: "Sign a temporary user out on all devices",
		Long: "End all sign-ins of a temporary user, given by name or ID. The account, its\n" +
			"password and its expiry stay, so the user can sign in again. This also helps when\n" +
			"Jellyfin refuses a sign-in because too many devices are signed in.\n\n" +
			"The user has no access for a few seconds. If this is killed just then, it stays\n" +
			"so: run \"jellyttl unlock\", and then this again.",
		Args: usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := u.canConfirm(yes); err != nil {
				return err
			}
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			user := args[0]
			if !yes {
				g, err := s.Show(cmd.Context(), user)
				if err != nil {
					return err
				}
				if err := app.CheckSignOut(g); err != nil {
					return err
				}
				var b strings.Builder
				fmt.Fprintf(&b, "Sign user %s (ID %s) out on all devices?\n%s\n", core.SanitizeText(g.Name), g.ID, app.SignOutNeedsPassword)
				writeSessions(&b, "Active sessions that will end:", g.Sessions)
				if err := u.confirm(cmd.Context(), b.String()); err != nil {
					return err
				}
				user = g.ID // Exactly the user that was confirmed.
			}
			r, err := s.SignOut(cmd.Context(), user)
			if err != nil {
				return err
			}
			if flags.json {
				return u.printJSON(signedOutJSON{guestToJSON(r.Guest), sessionsToJSON(r.Sessions)})
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Signed user %s (ID %s) out on all devices. The password still works.\n", core.SanitizeText(r.Guest.Name), r.Guest.ID)
			writeSessions(&b, "Sessions that ended:", r.Sessions)
			return u.print(b.String())
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}

func (u userCLI) revoke() *cobra.Command {
	var (
		flags userFlags
		yes   bool
	)
	cmd := &cobra.Command{
		Use:   "revoke USER",
		Short: "End a temporary user's access now",
		Long:  "Sign out a temporary user, given by name or ID, and delete the account.",
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := u.canConfirm(yes); err != nil {
				return err
			}
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			user := args[0]
			if !yes {
				g, err := s.Show(cmd.Context(), user)
				if err != nil {
					return err
				}
				if err := u.confirmRevoke(cmd.Context(), g); err != nil {
					return err
				}
				user = g.ID // Exactly the user that was confirmed.
			}
			r, err := s.Revoke(cmd.Context(), user)
			if err != nil {
				return err
			}
			u.warn(r.Warnings)
			if flags.json {
				ended := sessionsToJSON(r.Sessions)
				if r.SessionsUnknown {
					ended = nil
				}
				return u.printJSON(revokedJSON{r.ID, r.Name, true, ended, nonNil(r.Warnings)})
			}
			var b strings.Builder
			fmt.Fprintf(&b, "Deleted user %s (ID %s).\n", core.SanitizeText(r.Name), r.ID)
			if r.SessionsUnknown {
				b.WriteString("Sessions that ended: unknown\n")
			} else {
				writeSessions(&b, "Sessions that ended:", r.Sessions)
			}
			return u.print(b.String())
		},
	}
	flags.add(cmd)
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask for confirmation")
	return cmd
}

func (u userCLI) canConfirm(yes bool) error {
	if !yes && (!u.IsTerminal(u.In) || !u.IsTerminal(u.Err)) {
		return usageError{errors.New("cannot ask for confirmation without a terminal: use --yes")}
	}
	return nil
}

func (u userCLI) confirmRevoke(ctx context.Context, g app.Guest) error {
	var b strings.Builder
	fmt.Fprintf(&b, "Delete user %s (ID %s)?\n", core.SanitizeText(g.Name), g.ID)
	writeSessions(&b, "Active sessions that will end:", g.Sessions)
	return u.confirm(ctx, b.String())
}

// confirm shows the question, whose parts from the server must be sanitised.
func (u userCLI) confirm(ctx context.Context, question string) error {
	if _, err := fmt.Fprint(u.Err, question+"Type yes to continue: "); err != nil {
		return err
	}
	dropTyped(u.In)
	answer := make(chan string, 1)
	in := bufio.NewReader(u.In)
	go func() { // Reading cannot be cancelled, so Ctrl+C leaves it behind.
		line, _ := in.ReadString('\n')
		answer <- strings.ToLower(strings.TrimSpace(line))
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case a := <-answer:
		if a != "yes" && a != "y" {
			return errors.New("not confirmed, nothing was changed")
		}
		return nil
	}
}

func (u userCLI) libraries() *cobra.Command {
	var flags userFlags
	cmd := &cobra.Command{
		Use:   "libraries",
		Short: "List the server's libraries",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := u.service(cmd.Context(), flags)
			if err != nil {
				return err
			}
			libraries, err := s.Libraries(cmd.Context())
			if err != nil {
				return err
			}
			if flags.json {
				list := make([]libraryJSON, 0, len(libraries))
				for _, l := range libraries {
					list = append(list, libraryJSON{l.ID, l.Name, l.CollectionType})
				}
				return u.printJSON(list)
			}
			rows := [][]string{{"NAME", "ID", "TYPE"}}
			for _, l := range libraries {
				kind := l.CollectionType
				if kind == "" {
					kind = "mixed"
				}
				rows = append(rows, []string{l.Name, l.ID, kind})
			}
			return u.printTable(rows)
		},
	}
	flags.add(cmd)
	return cmd
}

func (u userCLI) presets() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "presets",
		Short: "List the permission presets and permissions",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(*cobra.Command, []string) error {
			if asJSON {
				return u.printJSON(presetsToJSON())
			}
			rows := [][]string{{"PRESET", "PERMISSIONS", "MAX SESSIONS", "DESCRIPTION"}}
			for _, p := range policy.Presets() {
				rows = append(rows, []string{p.Name, strings.Join(p.Permissions, ", "), fmt.Sprint(p.MaxSessions), p.Description})
			}
			if err := u.printTable(rows); err != nil {
				return err
			}
			rows = [][]string{{"PERMISSION", "FOR --allow AND --deny"}}
			for _, p := range policy.Permissions() {
				rows = append(rows, []string{p.Name, p.Description})
			}
			if err := u.print("\n"); err != nil {
				return err
			}
			return u.printTable(rows)
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func (u userCLI) print(text string) error {
	_, err := fmt.Fprint(u.Out, text)
	return err
}

func (u userCLI) printTable(rows [][]string) error {
	w := tabwriter.NewWriter(u.Out, 0, 0, 2, ' ', 0)
	for _, row := range rows {
		for i := range row {
			row[i] = core.SanitizeText(row[i])
		}
		if _, err := fmt.Fprintln(w, strings.Join(row, "\t")); err != nil {
			return err
		}
	}
	return w.Flush()
}

func (u userCLI) localTime(t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return t.In(u.Clock.Now().Location()).Format("2006-01-02 15:04 MST (UTC-07:00)")
}

func (u userCLI) writeGuest(b *strings.Builder, g app.Guest) {
	line := func(name, value string) { fmt.Fprintf(b, "%-40s%s\n", name+":", core.SanitizeText(value)) }
	line("Name", g.Name)
	if g.ID != "" {
		line("ID", g.ID)
		line("Status", guestStatus(g))
	}
	if !g.Expires.IsZero() {
		line("Expires", u.localTime(g.Expires))
		line("Time left", ttl.Format(g.Left))
		line("When the time runs out", string(g.OnExpiry))
	}
	for _, p := range g.Permissions {
		line(p.Label, p.Value)
	}
	if g.ID != "" {
		line("Last activity", u.localTime(g.LastActivity))
		writeSessions(b, "Sessions:", g.Sessions)
	}
}

func writeSessions(b *strings.Builder, title string, sessions []core.Session) {
	if len(sessions) == 0 {
		fmt.Fprintf(b, "%s none\n", title)
		return
	}
	fmt.Fprintln(b, title)
	for _, x := range sessions {
		fmt.Fprintf(b, "  %s, %s", core.SanitizeText(x.DeviceName), core.SanitizeText(x.Client))
		if x.NowPlaying != nil {
			fmt.Fprintf(b, ", playing %s", core.SanitizeText(x.NowPlaying.Name))
		}
		fmt.Fprintln(b)
	}
}

func guestStatus(g app.Guest) string {
	var flags []string
	for _, f := range []struct {
		on   bool
		text string
	}{
		{g.Damaged, "DAMAGED MARKER"}, {g.Unreadable, "UNREADABLE"}, {g.Administrator, "ADMINISTRATOR"}, {g.Overdue, "OVERDUE"},
		{g.Locked, "locked"}, {g.Disabled && !g.Locked, "disabled"},
	} {
		if f.on {
			flags = append(flags, f.text)
		}
	}
	if len(flags) == 0 {
		return "active"
	}
	return strings.Join(flags, ", ")
}

func playing(g app.Guest) string {
	var names []string
	for _, x := range g.Sessions {
		if x.NowPlaying != nil {
			names = append(names, x.NowPlaying.Name)
		}
	}
	return strings.Join(names, ", ")
}
