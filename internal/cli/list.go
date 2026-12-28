package cli

import (
	"fmt"
	"os"
	"text/tabwriter"

	"github.com/arjunmahishi/tinyapps/internal/core"
)

func listPages(args []string) error {
	var kind string
	if len(args) > 0 {
		kind = args[0]
		if kind == "" {
			return fmt.Errorf("invalid kind %q: expected apps or artifacts", kind)
		}
	}
	home, err := resolveHome()
	if err != nil {
		return err
	}
	pages, err := core.ListPages(home, kind)
	if err != nil {
		return err
	}

	table := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(table, "KIND\tNAME\tFILE"); err != nil {
		return fmt.Errorf("write list: %w", err)
	}
	for _, page := range pages {
		if _, err := fmt.Fprintf(table, "%s\t%s\t%s\n", page.Kind, page.Ref, page.File); err != nil {
			return fmt.Errorf("write list: %w", err)
		}
	}
	if err := table.Flush(); err != nil {
		return fmt.Errorf("write list: %w", err)
	}
	return nil
}
