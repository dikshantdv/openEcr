package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dikshantdv/openEcr/internal/auth"
	"github.com/dikshantdv/openEcr/internal/store"
)

var robotNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

type permFlags []store.Permission

func (p *permFlags) String() string { return fmt.Sprint(*p) }

func (p *permFlags) Set(v string) error {
	pattern, list, ok := strings.Cut(v, "=")
	if !ok {
		return fmt.Errorf("want PATTERN=ACTIONS, got %q", v)
	}
	if err := auth.ValidatePattern(pattern); err != nil {
		return err
	}
	var actions []string
	for _, a := range strings.Split(list, ",") {
		a = strings.TrimSpace(a)
		if !slices.Contains(auth.Actions, a) {
			return fmt.Errorf("unknown action %q (want pull, push or delete)", a)
		}
		if !slices.Contains(actions, a) {
			actions = append(actions, a)
		}
	}
	// Pushing needs pull too: docker checks which layers already exist before uploading.
	if slices.Contains(actions, "push") && !slices.Contains(actions, "pull") {
		actions = append([]string{"pull"}, actions...)
	}
	*p = append(*p, store.Permission{RepoPattern: pattern, Actions: actions})
	return nil
}

func runRobot(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("robot: want create, list or delete")
	}
	st, err := openStore(ctx)
	if err != nil {
		return err
	}
	defer st.Close()

	switch args[0] {
	case "create":
		fs := flag.NewFlagSet("robot create", flag.ContinueOnError)
		name := fs.String("name", "", "robot name (lowercase letters, digits, . _ -)")
		desc := fs.String("description", "", "what the robot is for")
		var perms permFlags
		fs.Var(&perms, "perm", "PATTERN=ACTIONS, repeatable")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if !robotNameRe.MatchString(*name) {
			return errors.New("--name must be 1-63 chars of lowercase letters, digits, . _ -")
		}
		if len(perms) == 0 {
			return errors.New("at least one --perm is required")
		}
		if taken, err := st.NameTaken(ctx, *name); err != nil || taken {
			if err == nil {
				err = fmt.Errorf("name %q is already used by a user or robot", *name)
			}
			return err
		}
		secret := auth.GenerateSecret()
		if _, err := st.CreateRobot(ctx, *name, *desc, auth.HashSecret(secret), perms); err != nil {
			if errors.Is(err, store.ErrExists) {
				return fmt.Errorf("robot %q already exists", *name)
			}
			return err
		}
		fmt.Printf("Robot %q created.\n\n  Username: %s\n  Secret:   %s\n\nSave the secret now; it cannot be shown again.\n", *name, *name, secret)
		return nil

	case "list":
		robots, err := st.ListRobots(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tPERMISSIONS\tCREATED\tLAST USED\tSTATUS")
		for _, r := range robots {
			var perms []string
			for _, p := range r.Permissions {
				perms = append(perms, p.RepoPattern+"="+strings.Join(p.Actions, ","))
			}
			status := "active"
			if r.Disabled {
				status = "disabled"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", r.Name, strings.Join(perms, " "),
				r.CreatedAt.Format(time.DateTime), fmtTime(r.LastUsedAt), status)
		}
		return tw.Flush()

	case "delete":
		fs := flag.NewFlagSet("robot delete", flag.ContinueOnError)
		name := fs.String("name", "", "robot name")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		if err := st.DeleteRobot(ctx, *name); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("robot %q not found", *name)
			}
			return err
		}
		fmt.Printf("Robot %q deleted.\n", *name)
		return nil
	}
	return fmt.Errorf("robot: unknown subcommand %q", args[0])
}

func fmtTime(t *time.Time) string {
	if t == nil {
		return "never"
	}
	return t.Format(time.DateTime)
}
