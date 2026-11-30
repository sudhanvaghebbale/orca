// Command orca-import adds a folder of photos to Orca: one post per day, dated from EXIF or the
// file's modification time. Running it again over the same folder skips what was already imported.
//
// The library is encrypted, so it asks for your Orca password (or reads one line from standard input
// when that isn't a terminal). It works while the server is running or stopped.
package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"

	"golang.org/x/term"

	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/importer"
	"github.com/sudhanva/orca/internal/library"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/posts"
	"github.com/sudhanva/orca/internal/vault"
)

func main() {
	log.SetFlags(0)
	dataDir := flag.String("data", "./data", "Orca's data folder (the same one the server uses)")
	dryRun := flag.Bool("dry-run", false, "report what would be imported, without importing it (still opens the database to check for duplicates)")
	tags := flag.String("tags", "", "tags to add to every imported post, e.g. \"trip, 2019\"")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Usage: orca-import [flags] <folder>\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	dir := flag.Arg(0)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		log.Fatalf("%s is not a folder", dir)
	}

	paths := config.Paths{Dir: *dataDir}
	settings, err := config.Open(paths.Settings())
	if err != nil {
		log.Fatal(err)
	}
	v, err := vault.Load(paths.Vault())
	if errors.Is(err, os.ErrNotExist) {
		log.Fatalf("no library in %s yet: start Orca and set it up in a browser first", paths.Dir)
	} else if err != nil {
		log.Fatal(err)
	}
	password, err := readPassword(v.Username())
	if err != nil {
		log.Fatal(err)
	}
	lib, err := library.Unlock(paths, v, v.Username(), password)
	if errors.Is(err, vault.ErrWrongCredentials) {
		log.Fatal("wrong password")
	} else if err != nil {
		log.Fatal(err)
	}
	database := lib.DB
	defer database.Close()
	store, err := photos.NewStore(paths.Uploads())
	if err != nil {
		log.Fatal(err)
	}
	cfg := settings.Get()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	res, err := importer.Run(ctx, database, store, dir, importer.Options{
		KeepOriginals: cfg.KeepOriginals,
		ThumbSize:     cfg.ThumbSize,
		Tags:          posts.ParseTags(*tags),
		DryRun:        *dryRun,
		Logf:          log.Printf,
	})
	verb := "Imported"
	if *dryRun {
		verb = "Would import"
	}
	log.Printf("%s %d photo(s) into %d post(s); %d duplicate(s) skipped, %d failed.",
		verb, res.Photos, res.Posts, res.Duplicates, res.Failed)
	if err != nil {
		log.Fatalf("stopped early: %v", err)
	}
	if res.Failed > 0 {
		os.Exit(1)
	}
}

// readPassword asks on the terminal without echoing, or reads one line from a pipe.
func readPassword(username string) (string, error) {
	if fd := int(os.Stdin.Fd()); term.IsTerminal(fd) {
		fmt.Fprintf(os.Stderr, "Orca password for %s: ", username)
		pw, err := term.ReadPassword(fd)
		fmt.Fprintln(os.Stderr)
		return string(pw), err
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", errors.New("no password on standard input")
	}
	return strings.TrimRight(line, "\r\n"), nil
}
