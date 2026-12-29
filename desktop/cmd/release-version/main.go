// release-version validates release names and synchronizes build metadata.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Hypostasis-Cat/HypoMux/desktop/internal/releaseversion"
)

func main() {
	if err := run(flag.CommandLine, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(flags *flag.FlagSet, args []string) error {
	version := flags.String("version", "", "release version (defaults to desktop/VERSION)")
	tag := flags.String("tag", "", "release tag, including the v prefix")
	root := flags.String("root", ".", "desktop directory")
	write := flags.Bool("write", false, "synchronize version metadata")
	check := flags.Bool("check", false, "verify version metadata without changing files")
	notes := flags.Bool("notes", false, "require nonempty versioned release notes")
	output := flags.String("github-output", "", "append version/channel outputs to this file")
	previous := flags.String("previous-manifest", "", "current update channel manifest")
	candidate := flags.String("candidate-manifest", "", "new update channel manifest")
	if err := flags.Parse(args); err != nil {
		return err
	}
	provided := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { provided[f.Name] = true })
	if flags.NArg() != 0 || (*write && *check) || (provided["tag"] && provided["version"]) || (*previous == "") != (*candidate == "") {
		return fmt.Errorf("invalid or conflicting arguments")
	}
	value := *version
	if provided["tag"] {
		if !strings.HasPrefix(*tag, "v") {
			return fmt.Errorf("release tags must start with v")
		}
		value = strings.TrimPrefix(*tag, "v")
	} else if !provided["version"] {
		data, err := os.ReadFile(filepath.Join(*root, "VERSION"))
		if err != nil {
			return err
		}
		value = strings.TrimSpace(string(data))
	}
	v, err := releaseversion.Parse(value)
	if err != nil {
		return err
	}
	if *previous != "" {
		oldData, err := os.ReadFile(*previous)
		if err != nil {
			return err
		}
		newData, err := os.ReadFile(*candidate)
		if err != nil {
			return err
		}
		if err := releaseversion.CheckChannelAdvance(v, oldData, newData); err != nil {
			return err
		}
	}
	if *notes {
		path := filepath.Join(*root, "..", ".github", "release-notes", "v"+v.String()+".md")
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			return fmt.Errorf("release notes are empty: %s", path)
		}
	}
	if *write || *check {
		if err := releaseversion.SyncMetadata(*root, v, *check); err != nil {
			return err
		}
	}
	metadata := fmt.Sprintf("version=%s\nwindows_version=%s\nprerelease=%t\nmake_latest=%t\nchannel=%s\n", v, v.Windows(), v.Prerelease(), !v.Prerelease(), v.Channel())
	if *output != "" {
		file, err := os.OpenFile(*output, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = file.WriteString(metadata)
		closeErr := file.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	fmt.Print(metadata)
	return nil
}
