package catalog

import (
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// A sheet can't make the grid larger than this, whatever spans it declares.
const (
	maxColumns = 200
	maxRows    = 50_000
	maxCells   = 1_500_000 // about 100 MB; a tab with 3,000 songs has 50,000
)

var errTooLarge = errors.New("the sheet is too large")

// cell is one cell of a sheet. A merged cell only has content in its top left corner.
type cell struct {
	text  string // lines separated by \n, each trimmed, with single spaces
	links []string
	image string
}

// readGrid places the cells of every table on the page in rows and columns, in order.
// Google splits a long sheet over several tables. Rows end at their last cell with content,
// so they have different lengths.
func readGrid(r io.Reader) ([][]cell, error) {
	var (
		grid   [][]cell
		row    []cell
		inRow  bool
		column int
		cells  int
		// spans counts the rows that a merged cell above still covers, by column.
		spans = make([]int, maxColumns)
		skip  atom.Atom // inside a script or style

		current          *cell
		text             strings.Builder
		colspan, rowspan int
	)
	endCell := func() {
		if current == nil {
			return
		}
		current.text = tidyLines(text.String())
		for _, u := range urlPattern.FindAllString(current.text, -1) {
			current.addLink(u)
		}
		for column < maxColumns && spans[column] > 0 {
			column++
		}
		for i := range colspan {
			if column+i >= maxColumns {
				break
			}
			if i == 0 && !current.isEmpty() {
				for len(row) <= column {
					row = append(row, cell{})
				}
				row[column] = *current
			}
			spans[column+i] = rowspan // the end of this row takes one off
		}
		column += colspan
		current = nil
	}
	endRow := func() {
		if !inRow {
			return
		}
		endCell()
		for i := range spans {
			spans[i] = max(spans[i]-1, 0)
		}
		cells += len(row)
		grid, row, inRow = append(grid, slices.Clone(row)), row[:0], false
	}

	z := html.NewTokenizer(r)
	for {
		kind := z.Next()
		if kind == html.ErrorToken {
			if err := z.Err(); !errors.Is(err, io.EOF) {
				return nil, err
			}
			endRow()
			return grid, nil
		}
		if len(grid) > maxRows || cells > maxCells {
			return nil, errTooLarge
		}
		if kind == html.TextToken {
			if current != nil && skip == 0 {
				// A newline in the source is only a space. Line breaks are tags.
				text.WriteString(strings.ReplaceAll(string(z.Text()), "\n", " "))
			}
			continue
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken && kind != html.EndTagToken {
			continue
		}
		token := z.Token()
		if kind == html.EndTagToken {
			switch token.DataAtom {
			case atom.Td:
				endCell()
			case atom.Tr, atom.Table:
				endRow()
			case skip:
				skip = 0
			}
			continue
		}
		switch token.DataAtom {
		case atom.Script, atom.Style:
			skip = token.DataAtom
		case atom.Tr:
			endRow()
			inRow, column = true, 0
		case atom.Td: // a th is a row number or a column letter
			endCell()
			if inRow {
				current = &cell{}
				text.Reset()
				colspan, rowspan = span(token, "colspan"), span(token, "rowspan")
			}
		case atom.Br, atom.P, atom.Li:
			if current != nil {
				text.WriteByte('\n')
			}
		case atom.A:
			if current != nil {
				current.addLink(attr(token, "href"))
			}
		case atom.Img:
			if current != nil && current.image == "" {
				current.image = attr(token, "src")
			}
		}
	}
}

func (c *cell) isEmpty() bool { return c.text == "" && c.image == "" && len(c.links) == 0 }

func attr(token html.Token, name string) string {
	for _, a := range token.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func span(token html.Token, name string) int {
	n, err := strconv.Atoi(attr(token, name))
	if err != nil {
		return 1
	}
	return min(max(n, 1), maxRows)
}

// urlPattern finds links that are only text, which is what a cell with several links has.
var urlPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

func (c *cell) addLink(raw string) {
	link := unwrapLink(strings.TrimSpace(raw))
	if link != "" && !slices.Contains(c.links, link) {
		c.links = append(c.links, link)
	}
}

// unwrapLink returns the target of a link that Google routes through its redirect page. It
// returns "" for anything that isn't a web link.
func unwrapLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if (u.Host == "www.google.com" || u.Host == "google.com") && u.Path == "/url" {
		target := u.Query().Get("q")
		if u, err = url.Parse(target); err != nil {
			return ""
		}
	}
	if u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return u.String()
}

// tidyLines collapses the spaces in each line, drops invisible characters and removes blank
// lines at the ends.
func tidyLines(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) && r != 0x200D { // emoji need their joiners
			return -1
		}
		return r
	}, s)
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.Join(strings.Fields(line), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
