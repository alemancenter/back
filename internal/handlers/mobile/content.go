package mobile

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Run is a piece of text with one style.
type Run struct {
	Text   string `json:"t"`
	Bold   bool   `json:"b,omitempty"`
	Italic bool   `json:"i,omitempty"`
	Href   string `json:"href,omitempty"`
}

// Block is one native element of an article. The app never renders HTML, so
// nothing an editor pastes can run a script on a student's phone.
type Block struct {
	Type  string     `json:"type"` // heading, paragraph, item, quote, image, table, link
	Level int        `json:"level,omitempty"`
	Mark  string     `json:"mark,omitempty"` // list marker
	Runs  []Run      `json:"runs,omitempty"`
	Src   string     `json:"src,omitempty"`
	Alt   string     `json:"alt,omitempty"`
	Rows  [][]string `json:"rows,omitempty"`
}

type blockBuilder struct {
	blocks []Block
	cur    Block
}

// Blocks turns stored article HTML into blocks.
func Blocks(source string) []Block {
	doc, err := html.ParseFragment(strings.NewReader(source), &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body})
	b := &blockBuilder{blocks: []Block{}}
	if err != nil {
		return b.blocks
	}
	b.start(Block{Type: "paragraph"})
	for _, n := range doc {
		b.walk(n, Run{})
	}
	b.flush()
	return b.blocks
}

func (b *blockBuilder) start(next Block) { b.flush(); b.cur = next }

func (b *blockBuilder) flush() {
	runs := b.cur.Runs
	for len(runs) > 0 && strings.TrimSpace(runs[0].Text) == "" {
		runs = runs[1:]
	}
	for len(runs) > 0 && strings.TrimSpace(runs[len(runs)-1].Text) == "" {
		runs = runs[:len(runs)-1]
	}
	if len(runs) > 0 {
		runs[0].Text = strings.TrimLeft(runs[0].Text, " \n\u00a0")
		runs[len(runs)-1].Text = strings.TrimRight(runs[len(runs)-1].Text, " \n\u00a0")
		b.cur.Runs = runs
		b.blocks = append(b.blocks, b.cur)
	}
	b.cur = Block{Type: b.cur.Type}
	if b.cur.Type != "quote" {
		b.cur.Type = "paragraph"
	}
}

func (b *blockBuilder) add(r Run) {
	if n := len(b.cur.Runs); n > 0 {
		last := &b.cur.Runs[n-1]
		if last.Bold == r.Bold && last.Italic == r.Italic && last.Href == r.Href {
			if strings.HasSuffix(last.Text, " ") || strings.HasSuffix(last.Text, "\n") {
				r.Text = strings.TrimLeft(r.Text, " ")
			}
			last.Text += r.Text
			return
		}
	}
	b.cur.Runs = append(b.cur.Runs, r)
}

func collapse(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		if s == "" {
			return ""
		}
		return " "
	}
	out := strings.Join(fields, " ")
	if strings.ContainsAny(s[:1], " \n\t\r") {
		out = " " + out
	}
	if strings.ContainsAny(s[len(s)-1:], " \n\t\r") {
		out += " "
	}
	return out
}

func (b *blockBuilder) children(n *html.Node, style Run) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.walk(c, style)
	}
}

func (b *blockBuilder) walk(n *html.Node, style Run) {
	if n.Type == html.TextNode {
		if t := collapse(n.Data); t != "" {
			style.Text = t
			b.add(style)
		}
		return
	}
	if n.Type != html.ElementNode {
		return
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Template, atom.Object, atom.Embed, atom.Form, atom.Button, atom.Input, atom.Svg:
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		level := int(n.Data[1] - '0')
		if level < 2 {
			level = 2
		}
		if level > 4 {
			level = 4
		}
		b.start(Block{Type: "heading", Level: level})
		b.children(n, style)
		b.flush()
	case atom.Br:
		b.add(Run{Text: "\n", Bold: style.Bold, Italic: style.Italic, Href: style.Href})
	case atom.Hr:
		b.flush()
	case atom.B, atom.Strong:
		style.Bold = true
		b.children(n, style)
	case atom.I, atom.Em:
		style.Italic = true
		b.children(n, style)
	case atom.A:
		style.Href = linkURL(attr(n, "href"))
		b.children(n, style)
	case atom.Img:
		if src := assetURL(attr(n, "src")); src != "" {
			b.flush()
			b.blocks = append(b.blocks, Block{Type: "image", Src: src, Alt: attr(n, "alt")})
		}
	case atom.Iframe, atom.Video:
		if src := linkURL(attr(n, "src")); src != "" {
			b.flush()
			b.blocks = append(b.blocks, Block{Type: "link", Src: watchURL(src), Alt: attr(n, "title")})
		}
	case atom.Ul, atom.Ol:
		b.flush()
		i := 0
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.DataAtom != atom.Li {
				continue
			}
			i++
			mark := "•"
			if n.DataAtom == atom.Ol {
				mark = itoa(i) + "."
			}
			b.start(Block{Type: "item", Mark: mark})
			b.children(c, style)
			b.flush()
		}
	case atom.Table:
		b.flush()
		if rows := tableRows(n); len(rows) > 0 {
			b.blocks = append(b.blocks, Block{Type: "table", Rows: rows})
		}
	case atom.Blockquote:
		b.start(Block{Type: "quote"})
		b.children(n, style)
		b.flush()
		b.cur.Type = "paragraph"
	case atom.P, atom.Div, atom.Section, atom.Article, atom.Figure, atom.Figcaption, atom.Header, atom.Footer, atom.Pre:
		// A list item that wraps its text in <p> must stay a list item.
		if len(b.cur.Runs) > 0 {
			b.flush()
		}
		b.children(n, style)
		b.flush()
	default:
		b.children(n, style)
	}
}

func tableRows(n *html.Node) [][]string {
	rows := [][]string{}
	var visit func(*html.Node)
	visit = func(n *html.Node) {
		if n.DataAtom == atom.Tr {
			row := []string{}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.DataAtom == atom.Td || c.DataAtom == atom.Th {
					row = append(row, strings.Join(strings.Fields(plain(c)), " "))
				}
			}
			if len(row) > 0 {
				rows = append(rows, row)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			visit(c)
		}
	}
	visit(n)
	return rows
}

func plain(n *html.Node) string {
	if n.Type == html.TextNode {
		return n.Data
	}
	if n.DataAtom == atom.Script || n.DataAtom == atom.Style {
		return ""
	}
	out := ""
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out += plain(c) + " "
	}
	return out
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// linkURL allows web and mail links only. A site path becomes a full address.
func linkURL(raw string) string {
	if strings.HasPrefix(raw, "//") {
		raw = "https:" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || raw == "" {
		return ""
	}
	switch u.Scheme {
	case "http", "https", "mailto":
		return raw
	case "":
		if strings.HasPrefix(raw, "/") {
			return "https://imanjo.com" + raw
		}
	}
	return ""
}

func watchURL(src string) string {
	if u, err := url.Parse(src); err == nil && strings.Contains(u.Host, "youtube") && strings.HasPrefix(u.Path, "/embed/") {
		return "https://www.youtube.com/watch?v=" + strings.TrimPrefix(u.Path, "/embed/")
	}
	return src
}

func itoa(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoa(i/10) + string(rune('0'+i%10))
}
