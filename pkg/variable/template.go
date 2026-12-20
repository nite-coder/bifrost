package variable

import "github.com/cloudwego/hertz/pkg/app"

type templatePart struct {
	text        string
	isDirective bool
}

// Template is a pre-parsed template made of literal and directive segments.
// It is safe for concurrent use after construction.
type Template struct {
	parts []templatePart
}

// ParseTemplate parses tmpl once into alternating literal and directive parts
// using the same directive syntax as ParseDirectives.
func ParseTemplate(tmpl string) *Template {
	if tmpl == "" {
		return &Template{}
	}

	locs := reIsVariable.FindAllStringIndex(tmpl, -1)
	if len(locs) == 0 {
		return &Template{
			parts: []templatePart{{text: tmpl}},
		}
	}

	parts := make([]templatePart, 0, len(locs)*2+1)
	pos := 0
	for _, loc := range locs {
		if loc[0] > pos {
			parts = append(parts, templatePart{text: tmpl[pos:loc[0]]})
		}
		parts = append(parts, templatePart{text: tmpl[loc[0]:loc[1]], isDirective: true})
		pos = loc[1]
	}
	if pos < len(tmpl) {
		parts = append(parts, templatePart{text: tmpl[pos:]})
	}
	return &Template{parts: parts}
}

// HasDirectives reports whether the template contains any directive token.
func (t *Template) HasDirectives() bool {
	if t == nil {
		return false
	}
	for _, p := range t.parts {
		if p.isDirective {
			return true
		}
	}
	return false
}

// Append renders the template into dst using AppendString for each directive.
func (t *Template) Append(dst []byte, c *app.RequestContext) []byte {
	if t == nil {
		return dst
	}
	for _, p := range t.parts {
		if p.isDirective {
			dst = AppendString(dst, p.text, c)
		} else {
			dst = append(dst, p.text...)
		}
	}
	return dst
}

// AppendFunc renders the template into dst, calling fn for each directive.
// If fn returns ok == true, its returned slice is used; otherwise AppendString
// is called for that directive.
func (t *Template) AppendFunc(
	dst []byte,
	c *app.RequestContext,
	fn func(dst []byte, key string, c *app.RequestContext) ([]byte, bool),
) []byte {
	if t == nil {
		return dst
	}
	for _, p := range t.parts {
		if !p.isDirective {
			dst = append(dst, p.text...)
			continue
		}
		if out, ok := fn(dst, p.text, c); ok {
			dst = out
			continue
		}
		dst = AppendString(dst, p.text, c)
	}
	return dst
}
