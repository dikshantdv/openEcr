// Command openecr runs the registry gateway and manages it from the command line.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/dikshantdv/openEcr/internal/config"
	"github.com/dikshantdv/openEcr/internal/store"
)

var version = "dev"

const usageText = `openecr: container registry gateway

Usage:
  openecr serve                        run the gateway, API and web UI (config: GW_* env vars)
  openecr scanner                      run a Trivy scan worker (needs the trivy binary)

  openecr user create --username U [--email E] [--admin]   (password on stdin)
  openecr user passwd --username U                         (password on stdin)
  openecr user list | user delete --username U
  openecr project create --name P [--quota 10GiB] [--proxy-cache NAME]
  openecr project member --name P --user U --role developer
  openecr project list | project delete --name P
  openecr robot create --name NAME --perm PATTERN=ACTIONS [--perm ...] [--description TEXT]
  openecr robot list | robot delete --name NAME

  openecr retention add --name N --repos GLOB --rules JSON [--untagged-grace 7d]
  openecr retention list | retention delete --id ID
  openecr retention run [--dry-run]
  openecr immutable add --repos GLOB --tags REGEX | immutable list | immutable delete --id ID
  openecr gc [--dry-run] [--grace 2m] [--safety-window 2h]
                                            garbage-collect unreferenced blobs (no downtime)
  openecr reconcile                    rebuild the metadata database from storage
  openecr tags [--repo REPOSITORY]     list tags known to the gateway
  openecr version

Permissions: PATTERN is a repository glob (* one segment, ** any depth),
ACTIONS a comma list of pull,push,delete. Example: --perm 'apps/**=pull,push'
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(ctx)
	case "robot":
		err = runRobot(ctx, os.Args[2:])
	case "tags":
		err = runTags(ctx, os.Args[2:])
	case "scanner":
		err = runScanner(ctx, os.Args[2:])
	case "user":
		err = runUser(ctx, os.Args[2:])
	case "project":
		err = runProject(ctx, os.Args[2:])
	case "retention":
		err = runRetention(ctx, os.Args[2:])
	case "immutable":
		err = runImmutable(ctx, os.Args[2:])
	case "gc":
		err = runGC(ctx, os.Args[2:])
	case "reconcile":
		err = runReconcile(ctx, os.Args[2:])
	case "version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Print(usageText)
	default:
		fmt.Fprint(os.Stderr, usageText)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func openStore(ctx context.Context) (*store.Store, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	return store.Open(ctx, cfg.DBPath)
}
