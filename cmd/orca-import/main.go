// Command orca-import adds a folder of photos to Orca: one post per day, dated from EXIF or the
// file's modification time. Running it again over the same folder skips what was already imported.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"

	"github.com/sudhanva/orca/internal/config"
	"github.com/sudhanva/orca/internal/db"
	"github.com/sudhanva/orca/internal/importer"
	"github.com/sudhanva/orca/internal/photos"
	"github.com/sudhanva/orca/internal/posts"
)

func main() {
	log.SetFlags(0)
	envFile := flag.String("env", ".env", "path to a .env file (optional)")
	dryRun := flag.Bool("dry-run", false, "report what would be imported, without importing it (still opens the database to check for duplicates)")
	gps := flag.Bool("gps", false, "keep the photos' GPS location (default: the STORE_GPS_DEFAULT setting)")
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

	if err := config.LoadDotEnv(*envFile); err != nil {
		log.Fatal(err)
	}
	cfg, err := config.LoadStorage()
	if err != nil {
		log.Fatal(err)
	}
	storeGPS := cfg.StoreGPSDefault
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "gps" {
			storeGPS = *gps
		}
	})

	database, err := db.Open(cfg.DBPath)
	if err != nil {
		log.Fatal(err)
	}
	defer database.Close()
	store, err := photos.NewStore(cfg.UploadsDir)
	if err != nil {
		log.Fatal(err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	res, err := importer.Run(ctx, database, store, dir, importer.Options{
		StoreGPS:      storeGPS,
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
