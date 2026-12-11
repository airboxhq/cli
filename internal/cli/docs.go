package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// entry is one page or section of the docs' search index, as /docs/search.json gives it.
type entry struct {
	Title   string `json:"t"`
	Group   string `json:"g"`
	Heading string `json:"h"`
	URL     string `json:"u"`
	Text    string `json:"x"`
	Keys    string `json:"k"`
}

type hit struct {
	Title    string `json:"title"`
	Heading  string `json:"heading,omitempty"`
	URL      string `json:"url"`
	Markdown string `json:"markdown"`
	Excerpt  string `json:"excerpt"`
}

var slugPattern = regexp.MustCompile(`^(api/)?[a-z-]+$`)

func siteURL() string {
	if site := os.Getenv("AIRBOX_SITE_URL"); site != "" {
		return strings.TrimRight(site, "/")
	}

	return DefaultSiteURL
}

func (a *app) docsCommand() *cobra.Command {
	cmd := &cobra.Command{Use: "docs", Short: "Search and read the Airbox docs, no key needed"}
	cmd.AddCommand(a.searchDocsCommand(), a.readDocCommand())

	return cmd
}

func (a *app) searchDocsCommand() *cobra.Command {
	var limit int
	cmd := &cobra.Command{
		Use:     "search <query>",
		Short:   "Search the guides and the API reference, best sections first",
		Example: "  airbox docs search webhook signature\n  airbox docs search send template",
		Args:    cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			raw, err := a.fetch(cmd, siteURL()+"/docs/search.json", "application/json")
			if err != nil {
				return err
			}
			var entries []entry
			if err := json.Unmarshal(raw, &entries); err != nil {
				return fmt.Errorf("the docs index did not parse: %w", err)
			}

			hits := []hit{}
			for _, found := range rank(entries, terms(strings.Join(args, " ")), limit) {
				hits = append(hits, hit{
					Title:    found.Title,
					Heading:  found.Heading,
					URL:      found.URL,
					Markdown: siteURL() + "/docs/" + slugOf(found.URL) + ".md",
					Excerpt:  shorten(found.Text, 300),
				})
			}
			if a.json() {
				return a.print(hits)
			}
			if len(hits) == 0 {
				fmt.Fprintln(a.stdout, "Nothing in the docs matches. airbox docs read llms lists every page.")
				return nil
			}
			for _, found := range hits {
				title := found.Title
				if found.Heading != "" {
					title += " › " + found.Heading
				}
				fmt.Fprintf(a.stdout, "%s\n  %s\n", title, found.URL)
				if found.Excerpt != "" {
					fmt.Fprintf(a.stdout, "  %s\n", shorten(found.Excerpt, 160))
				}
				fmt.Fprintln(a.stdout)
			}

			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 8, "how many sections")

	return cmd
}

func (a *app) readDocCommand() *cobra.Command {
	return &cobra.Command{
		Use:     "read <page>",
		Short:   "Print a docs page as Markdown, by its slug or address",
		Example: "  airbox docs read quickstart\n  airbox docs read api/send-text\n  airbox docs read llms    every page, as links",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug := slugOf(args[0])
			if !slugPattern.MatchString(slug) {
				return fmt.Errorf("there is no docs page %q: airbox docs search finds one", args[0])
			}
			path := "/docs/" + slug + ".md"
			if slug == "llms" {
				path = "/docs/llms.txt"
			}

			raw, err := a.fetch(cmd, siteURL()+path, "text/markdown")
			if err != nil {
				return err
			}
			_, err = a.stdout.Write(raw)

			return err
		},
	}
}

func (a *app) fetch(cmd *cobra.Command, address, accept string) ([]byte, error) {
	request, err := http.NewRequestWithContext(a.context(cmd), http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", accept)

	response, err := a.http().Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()

	if response.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("there is no docs page at %s: airbox docs search finds one", address)
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the docs answered %s for %s", response.Status, address)
	}

	return io.ReadAll(response.Body)
}

// slugOf turns what was given, quickstart, api/send-text, /docs/webhooks or a full address, into a page's slug.
func slugOf(page string) string {
	if parsed, err := url.Parse(page); err == nil && parsed.Scheme != "" {
		page = parsed.Path
	}
	page, _, _ = strings.Cut(page, "#")
	page, _, _ = strings.Cut(page, "?")
	page = strings.TrimSuffix(strings.Trim(page, "/"), ".md")
	page = strings.TrimPrefix(strings.TrimPrefix(page, "en/"), "docs")
	page = strings.Trim(page, "/")

	switch page {
	case "":
		return "introduction"
	case "api":
		return "api/overview"
	}

	return page
}

func terms(query string) []string {
	return strings.Fields(strings.ToLower(query))
}

// rank keeps the entries that hold every word, a title match first, then a heading's: the site's own search.
func rank(entries []entry, words []string, limit int) []entry {
	type scored struct {
		entry entry
		score int
	}
	found := []scored{}
	for _, candidate := range entries {
		if score := scoreOf(candidate, words); score > 0 {
			found = append(found, scored{candidate, score})
		}
	}
	sort.SliceStable(found, func(i, j int) bool { return found[i].score > found[j].score })

	ranked := []entry{}
	for i := 0; i < len(found) && i < limit; i++ {
		ranked = append(ranked, found[i].entry)
	}

	return ranked
}

func scoreOf(candidate entry, words []string) int {
	if len(words) == 0 {
		return 0
	}
	title, heading := strings.ToLower(candidate.Title), strings.ToLower(candidate.Heading)
	text := strings.ToLower(candidate.Text + " " + candidate.Keys)

	total := 0
	for _, word := range words {
		inTitle, inHeading, inText := strings.Index(title, word), strings.Index(heading, word), strings.Index(text, word)
		if inTitle < 0 && inHeading < 0 && inText < 0 {
			return 0
		}
		total += position(inTitle, 12, 8) + position(inHeading, 7, 5)
		if inText >= 0 {
			total++
		}
	}
	if candidate.Heading == "" {
		total++
	}

	return total
}

func position(at, first, later int) int {
	switch {
	case at == 0:
		return first
	case at > 0:
		return later
	}

	return 0
}
