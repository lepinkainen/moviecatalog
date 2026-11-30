package importer

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/lepinkainen/moviecatalog/internal/criterion"
)

// Parse reads the saved list page and returns its rows in page order.
func Parse(r io.Reader) ([]criterion.Release, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, err
	}
	var releases []criterion.Release
	var rowErr error
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if rowErr != nil {
			return
		}
		if n.Type == html.ElementNode && n.Data == "tr" && hasClass(n, "gridFilm") {
			rel, err := parseRow(n)
			if err != nil {
				rowErr = err
				return
			}
			releases = append(releases, rel)
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	if rowErr != nil {
		return nil, rowErr
	}
	if len(releases) == 0 {
		return nil, fmt.Errorf("no releases found: is this the saved page of %s?", criterion.SourceURL)
	}
	return releases, nil
}

func parseRow(tr *html.Node) (criterion.Release, error) {
	rel := criterion.Release{URL: attr(tr, "data-href")}
	switch {
	case strings.Contains(rel.URL, "/films/"):
		rel.Kind = criterion.KindFilm
	case strings.Contains(rel.URL, "/boxsets/"):
		rel.Kind = criterion.KindBoxset
	default:
		return rel, fmt.Errorf("row with unknown link %q", rel.URL)
	}
	for td := tr.FirstChild; td != nil; td = td.NextSibling {
		if td.Type != html.ElementNode || td.Data != "td" {
			continue
		}
		text := cellText(td)
		switch {
		case hasClass(td, "g-spine"):
			if text != "" {
				n, err := strconv.Atoi(text)
				if err != nil {
					return rel, fmt.Errorf("%s: spine %q: %w", rel.URL, text, err)
				}
				rel.Spine = &n
			}
		case hasClass(td, "g-title"):
			rel.Title = text
		case hasClass(td, "g-director"):
			rel.Director = text
		case hasClass(td, "g-country"):
			for _, c := range strings.Split(text, ",") {
				if c = strings.TrimSpace(c); c != "" {
					rel.Countries = append(rel.Countries, c)
				}
			}
		case hasClass(td, "g-year"):
			if text != "" {
				n, err := strconv.Atoi(text)
				if err != nil {
					return rel, fmt.Errorf("%s: year %q: %w", rel.URL, text, err)
				}
				rel.Year = &n
			}
		}
	}
	if rel.Title == "" {
		return rel, fmt.Errorf("%s: row without a title", rel.URL)
	}
	return rel, nil
}

// cellText returns a cell's text with whitespace (including &nbsp;, which
// empty box set cells hold) collapsed.
func cellText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
			b.WriteByte(' ')
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(strings.ReplaceAll(b.String(), " ", " ")), " ")
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}
