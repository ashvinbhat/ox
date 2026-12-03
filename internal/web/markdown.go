package web

import (
	"html"
	"html/template"
	"regexp"
	"strings"
)

// markdown renders Drover's text: paragraphs, lists, headings (as bold
// lines), fenced code, tables, inline code, bold and links. Everything is
// escaped first; the only markup is what this writes, and links go to
// https pages only.
func markdown(src string) template.HTML {
	var b strings.Builder
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	var para []string
	flush := func() {
		if len(para) > 0 {
			b.WriteString("<p>" + inline(strings.Join(para, "\n")) + "</p>")
			para = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trim := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trim, "```"):
			flush()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			b.WriteString("<pre class=\"md-code\"><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>")
		case trim == "":
			flush()
		case heading.MatchString(trim):
			flush()
			b.WriteString("<p class=\"md-h\"><b>" + inline(heading.ReplaceAllString(trim, "")) + "</b></p>")
		case bullet.MatchString(line) || numbered.MatchString(line):
			flush()
			ordered := numbered.MatchString(line)
			tag, item := "ul", bullet
			if ordered {
				tag, item = "ol", numbered
			}
			b.WriteString("<" + tag + ">")
			for ; i < len(lines) && item.MatchString(lines[i]); i++ {
				text := item.ReplaceAllString(lines[i], "")
				// A wrapped item carries on in indented lines.
				for i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  ") && !bullet.MatchString(lines[i+1]) && !numbered.MatchString(lines[i+1]) && strings.TrimSpace(lines[i+1]) != "" {
					i++
					text += " " + strings.TrimSpace(lines[i])
				}
				b.WriteString("<li>" + inline(text) + "</li>")
			}
			i--
			b.WriteString("</" + tag + ">")
		case strings.HasPrefix(trim, "|"):
			flush()
			var rows [][]string
			for ; i < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i]), "|"); i++ {
				cells := strings.Split(strings.Trim(strings.TrimSpace(lines[i]), "|"), "|")
				if tableRule.MatchString(strings.TrimSpace(lines[i])) {
					continue
				}
				rows = append(rows, cells)
			}
			i--
			b.WriteString("<div class=\"md-table\"><table>")
			for r, cells := range rows {
				cell := "td"
				if r == 0 {
					cell = "th"
				}
				b.WriteString("<tr>")
				for _, c := range cells {
					b.WriteString("<" + cell + ">" + inline(strings.TrimSpace(c)) + "</" + cell + ">")
				}
				b.WriteString("</tr>")
			}
			b.WriteString("</table></div>")
		case strings.HasPrefix(trim, ">"):
			flush()
			b.WriteString("<blockquote>" + inline(strings.TrimSpace(strings.TrimPrefix(trim, ">"))) + "</blockquote>")
		default:
			para = append(para, trim)
		}
	}
	flush()
	return template.HTML(b.String())
}

var (
	heading   = regexp.MustCompile(`^#{1,6}\s+`)
	bullet    = regexp.MustCompile(`^\s{0,3}[-*•]\s+`)
	numbered  = regexp.MustCompile(`^\s{0,3}\d{1,3}[.)]\s+`)
	tableRule = regexp.MustCompile(`^\|[\s:|-]+\|$`)
	codeSpan  = regexp.MustCompile("`([^`\n]+)`")
	bold      = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)
	link      = regexp.MustCompile(`\[([^\]\n]+)\]\((https://[^\s)]+|#local_[A-Za-z0-9-]{1,64})\)`)
	bareURL   = regexp.MustCompile(`(^|[\s(])(https://[^\s<)]+[^\s<).,;:!?'"])`)
)

// inline renders one block's text: code spans first (nothing inside them
// is markup), then links, bold and bare URLs, over escaped text.
func inline(s string) string {
	s = strings.NewReplacer("\x00", "", "\x01", "").Replace(s)
	var codes []string
	s = codeSpan.ReplaceAllStringFunc(s, func(m string) string {
		codes = append(codes, "<code>"+html.EscapeString(codeSpan.FindStringSubmatch(m)[1])+"</code>")
		return "\x00" + string(rune('a'+len(codes)-1)) + "\x00"
	})
	var links []string
	s = link.ReplaceAllStringFunc(s, func(m string) string {
		sm := link.FindStringSubmatch(m)
		if u := threadURL(strings.TrimPrefix(sm[2], "#")); u != "" {
			// A link to a desktop thread, as threads write them: its page here.
			links = append(links, `<a href="`+u+`">`+html.EscapeString(sm[1])+`</a>`)
		} else {
			links = append(links, `<a href="`+html.EscapeString(sm[2])+`" target="_blank" rel="noopener noreferrer">`+html.EscapeString(sm[1])+`</a>`)
		}
		return "\x01" + string(rune('a'+len(links)-1)) + "\x01"
	})
	s = html.EscapeString(s)
	s = bareURL.ReplaceAllStringFunc(s, func(m string) string {
		sm := bareURL.FindStringSubmatch(m)
		u := html.UnescapeString(sm[2])
		return sm[1] + `<a href="` + html.EscapeString(u) + `" target="_blank" rel="noopener noreferrer">` + sm[2] + `</a>`
	})
	s = bold.ReplaceAllString(s, "<b>$1</b>")
	s = strings.ReplaceAll(s, "\n", "<br>")
	for i, l := range links {
		s = strings.Replace(s, "\x01"+string(rune('a'+i))+"\x01", l, 1)
	}
	for i, c := range codes {
		s = strings.Replace(s, "\x00"+string(rune('a'+i))+"\x00", c, 1)
	}
	return s
}
