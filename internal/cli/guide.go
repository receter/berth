package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/receter/berth/guides"
)

// cmdGuide prints the Docker guides. Without a stack it prints the general
// guide and lists the stacks; with one, that stack's guide and its template
// files. The same text is served to agents by the get_guide tool.
func cmdGuide(args []string) error {
	switch len(args) {
	case 0:
		fmt.Print(guides.General())
		fmt.Printf("\n## Stack guides\n\nRun \"berth guide <stack>\" for one of: %s\n", strings.Join(guides.Stacks(), ", "))
		return nil
	case 1:
		g, err := guides.Get(args[0])
		if err != nil {
			return err
		}
		printGuide(os.Stdout, g)
		return nil
	}
	return usageError("berth guide [stack]")
}

// printGuide writes a stack guide as Markdown, each template in a code block
// that is fenced with more backticks than the template contains.
func printGuide(w io.Writer, g guides.Guide) {
	fmt.Fprint(w, g.Text)
	for _, f := range g.Files {
		fence := "```"
		for strings.Contains(f.Content, fence) {
			fence += "`"
		}
		fmt.Fprintf(w, "\n## Template: %s\n\n%s\n%s%s\n", f.Path, fence, strings.TrimRight(f.Content, "\n")+"\n", fence)
	}
}
