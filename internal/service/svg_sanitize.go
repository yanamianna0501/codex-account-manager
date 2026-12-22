package service

import (
	"bytes"
	"encoding/xml"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/yanamianna0501/codex-account-manager/internal/wire"
)

const (
	maxSVG = 200 << 10
	svgNS  = "http://www.w3.org/2000/svg"
)

type SVGMetrics struct {
	Valid      bool   `json:"svg_valid"`
	Bytes      int    `json:"svg_bytes"`
	Elements   int    `json:"svg_elements"`
	Primitives int    `json:"svg_primitives"`
	PathCmds   int    `json:"svg_path_cmds"`
	Colors     int    `json:"svg_colors"`
	HasViewBox bool   `json:"svg_has_viewbox"`
	ArtifactID string `json:"svg_artifact_id,omitempty"`
	Review     string `json:"review_status,omitempty"`
}

func (m SVGMetrics) passed() bool { return m.Valid && m.Primitives >= 6 }

func (m SVGMetrics) validRecord() bool {
	if !m.Valid {
		return m.ArtifactID == "" && m.Review == ""
	}
	return accountDigestRE.MatchString(m.ArtifactID) && (m.Review == "pending" || verdictLabels[m.Review] != "")
}

// These grammars apply to decoded, unqualified attribute values only.
var (
	svgID        = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_.-]{0,63}$`)
	svgRef       = regexp.MustCompile(`^url\(#[a-zA-Z_][a-zA-Z0-9_.-]{0,63}\)$`)
	svgColor     = regexp.MustCompile(`^(#[0-9a-fA-F]{3,4}|#[0-9a-fA-F]{6}([0-9a-fA-F]{2})?|[a-zA-Z]{1,24}|rgba?\([0-9.,% +\-]+\)|hsla?\([0-9.,% +\-]+\))$`)
	svgPath      = regexp.MustCompile(`^[MmZzLlHhVvCcSsQqTtAa0-9eE+.,\s-]+$`)
	svgList      = regexp.MustCompile(`^[0-9eE+.,\s-]+$`)
	svgTransform = regexp.MustCompile(`^((translate|scale|rotate|matrix|skewX|skewY)\([0-9eE+.,\s-]+\)[,\s]*)+$`)
	svgCaption   = regexp.MustCompile(`^[\pL\pN ,，。()_-]{1,96}$`)
)

func svgNumber(v string) (float64, bool) {
	n, e := strconv.ParseFloat(v, 64)
	return n, e == nil && math.Abs(n) <= 1e6
}

func safeSVGAttr(k, v string) bool {
	switch k {
	case "id":
		return svgID.MatchString(v)
	case "d":
		return svgPath.MatchString(v)
	case "points", "stroke-dasharray":
		return svgList.MatchString(v)
	case "fill", "stroke":
		return svgRef.MatchString(v) || svgColor.MatchString(v)
	case "stop-color":
		return svgColor.MatchString(v)
	case "clip-path":
		return svgRef.MatchString(v)
	case "gradientTransform", "transform":
		return len(v) <= 1024 && svgTransform.MatchString(v)
	case "fill-rule":
		return v == "evenodd" || v == "nonzero"
	case "stroke-linecap":
		return v == "round" || v == "square" || v == "butt"
	case "stroke-linejoin":
		return v == "round" || v == "bevel" || v == "miter"
	case "gradientUnits":
		return v == "userSpaceOnUse" || v == "objectBoundingBox"
	case "spreadMethod":
		return v == "pad" || v == "reflect" || v == "repeat"
	case "width", "height", "cx", "cy", "r", "rx", "ry", "x", "y", "x1", "y1", "x2", "y2", "fx", "fy", "offset", "fill-opacity", "stroke-width", "stroke-opacity", "opacity", "stop-opacity":
		_, ok := svgNumber(strings.TrimSuffix(strings.TrimSuffix(v, "%"), "px"))
		return ok
	}
	return false
}

func canvas(attrs []xml.Attr) ([]xml.Attr, bool) {
	w, h := 800., 600.
	var box string
	for _, a := range attrs {
		if a.Name.Space != "" {
			continue
		}
		switch a.Name.Local {
		case "viewBox":
			box = a.Value
		case "width", "height":
			n, ok := svgNumber(strings.TrimSuffix(a.Value, "px"))
			if ok && n >= 1 {
				if a.Name.Local == "width" {
					w = n
				} else {
					h = n
				}
			}
		}
	}
	num := func(n float64) string { return strconv.FormatFloat(n, 'f', -1, 64) }
	fields := strings.Fields(strings.ReplaceAll(box, ",", " "))
	valid := len(fields) == 4
	if valid {
		for i, v := range fields {
			n, ok := svgNumber(v)
			if !ok || i >= 2 && n < 1 {
				valid = false
				break
			}
			fields[i] = num(n)
		}
	}
	if valid {
		box = strings.Join(fields, " ")
		w, _ = svgNumber(fields[2])
		h, _ = svgNumber(fields[3])
	} else {
		box = "0 0 " + num(w) + " " + num(h)
	}
	scale := min(1., 2048/max(w, h))
	attr := func(k, v string) xml.Attr { return xml.Attr{Name: xml.Name{Local: k}, Value: v} }
	return []xml.Attr{attr("xmlns", svgNS), attr("width", num(max(1, math.Round(w*scale)))), attr("height", num(max(1, math.Round(h*scale)))), attr("viewBox", box)}, valid
}

// Read exactly one drawing, allowing a surrounding Markdown fence or prose.
// Nothing from the input is copied as markup. Unknown subtrees are discarded.
func sanitizeSVG(answer string) (string, SVGMetrics) {
	start := strings.Index(answer, "<svg")
	if start < 0 {
		return "", SVGMetrics{}
	}
	dec := xml.NewDecoder(strings.NewReader(answer[start:min(len(answer), start+maxSVG)]))
	var out bytes.Buffer
	enc := xml.NewEncoder(&out)
	var stack []string
	var m SVGMetrics
	colors := map[string]bool{}
	skip := 0
	for {
		tok, err := dec.Token()
		if err != nil || out.Len() > maxSVG {
			return "", SVGMetrics{}
		}
		switch t := tok.(type) {
		case xml.Directive, xml.ProcInst:
			return "", SVGMetrics{}
		case xml.StartElement:
			name := t.Name.Local
			root := len(stack) == 0
			if root && name != "svg" || len(stack)+skip >= 64 {
				return "", SVGMetrics{}
			}
			if skip > 0 || !root && (name == "svg" || t.Name.Space != "" && t.Name.Space != svgNS || stack[len(stack)-1] == "title" || stack[len(stack)-1] == "desc") {
				skip++
				continue
			}
			switch name {
			case "svg", "g", "title", "desc", "defs", "linearGradient", "radialGradient", "stop", "clipPath":
			case "path", "circle", "ellipse", "rect", "line", "polyline", "polygon":
				m.Primitives++
			default:
				skip++
				continue
			}
			node := xml.StartElement{Name: xml.Name{Local: name}}
			if root {
				node.Attr, m.HasViewBox = canvas(t.Attr)
			}
			seen := map[string]bool{}
			for _, a := range t.Attr {
				k, v := a.Name.Local, strings.TrimSpace(a.Value)
				if a.Name.Space != "" {
					continue
				}
				if seen[k] {
					return "", SVGMetrics{}
				}
				seen[k] = true
				if root && (k == "width" || k == "height") || !safeSVGAttr(k, v) {
					continue
				}
				a.Value = v
				node.Attr = append(node.Attr, a)
				if name == "path" && k == "d" {
					for _, r := range v {
						if strings.ContainsRune("MmZzLlHhVvCcSsQqTtAa", r) {
							m.PathCmds++
						}
					}
				}
				if (k == "fill" || k == "stroke" || k == "stop-color") && v != "none" && !svgRef.MatchString(v) {
					colors[strings.ToLower(v)] = true
				}
			}
			m.Elements++
			stack = append(stack, name)
			tok = node
		case xml.CharData:
			if skip > 0 || len(stack) == 0 || (stack[len(stack)-1] != "title" && stack[len(stack)-1] != "desc") || !svgCaption.Match(t) {
				continue
			}
		case xml.EndElement:
			if skip > 0 {
				skip--
				continue
			}
			tok = xml.EndElement{Name: xml.Name{Local: stack[len(stack)-1]}}
			stack = stack[:len(stack)-1]
		default:
			continue
		}
		if enc.EncodeToken(tok) != nil {
			return "", SVGMetrics{}
		}
		if len(stack) == 0 {
			break
		}
	}
	if enc.Close() != nil || out.Len() > maxSVG {
		return "", SVGMetrics{}
	}
	check := xml.NewDecoder(bytes.NewReader(out.Bytes()))
	for {
		_, err := check.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", SVGMetrics{}
		}
	}
	svg := out.String()
	m.Valid, m.Bytes, m.Colors, m.ArtifactID, m.Review = true, len(svg), len(colors), wire.Hash(svg), "pending"
	return svg, m
}
