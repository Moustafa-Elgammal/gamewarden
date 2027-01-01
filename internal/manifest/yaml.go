package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

const (
	// maxNesting is far more than a manifest needs, which is 6. It counts brackets, and dashes on one
	// line ("- - - a"). The parser takes minutes on thousands of the first, and gigabytes on the
	// others. Nesting over many lines needs so many spaces that maxManifest bounds it.
	maxNesting = 20
	// maxTokens is what about 1,000 tools have. The library compares every key with the others.
	maxTokens = 50_000
	// maxWritten bounds a document with every alias replaced by what it stands for.
	maxWritten = 1 << 20
	// maxLine bounds the lines that an error message may show.
	maxLine = 2000
)

// decodeYAML reads data into m. The library panics on some broken documents, which is one more mistake here.
// wrong has what it read as something else than what is written.
func decodeYAML(data []byte, m *Manifest) (wrong found, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("manifest: decode yaml: this document cannot be read (%v)", p)
		}
	}()
	if err := checkYAML(data); err != nil {
		return found{}, err
	}
	if err := yaml.UnmarshalWithOptions(data, m, yaml.Strict()); err != nil {
		return found{}, fmt.Errorf("manifest: decode yaml: %s", yaml.FormatError(err, false, !hasLongLine(data)))
	}
	return misread(data), nil
}

// checkYAML refuses a document that is small as a file and huge once it is read. An alias repeats a
// part without repeating its text, so a few lines can stand for gigabytes. People who may only draft
// upload manifests too, and the gateway that reads them serves the players.
func checkYAML(data []byte) error {
	depth, dashes, line, aliases := 0, 0, 0, false
	tokens := lexer.Tokenize(string(data))
	if len(tokens) > maxTokens {
		return errors.New("manifest: yaml: too many values")
	}
	for _, t := range tokens {
		switch t.Type {
		case token.SequenceStartType, token.MappingStartType:
			if depth++; depth > maxNesting {
				return errors.New("manifest: yaml: nested too deeply")
			}
		case token.SequenceEndType, token.MappingEndType:
			depth--
		case token.SequenceEntryType:
			if t.Position.Line != line {
				line, dashes = t.Position.Line, 0
			}
			if dashes++; dashes > maxNesting {
				return errors.New("manifest: yaml: nested too deeply")
			}
		case token.AliasType:
			aliases = true
		default:
		}
	}
	if !aliases {
		return nil
	}
	f, err := parser.ParseBytes(data, 0)
	if err != nil {
		return nil //nolint:nilerr // the decoder finds the same mistake and shows where it is
	}
	size, anchors := 0, map[string]int{}
	for _, d := range f.Docs {
		size += written(d.Body, anchors)
	}
	if size > maxWritten {
		return errors.New("manifest: yaml: the aliases make this document larger than 1 MiB")
	}
	return nil
}

// written is about how long n is with every alias written out, and never much more than maxWritten.
// anchors holds the same for each anchor so far.
func written(n ast.Node, anchors map[string]int) int {
	size := 1
	add := func(n ast.Node) { size = min(size+written(n, anchors), maxWritten+1) }
	switch n := n.(type) {
	case nil:
	case *ast.AliasNode:
		size += anchors[n.Value.String()]
	case *ast.AnchorNode:
		add(n.Value)
		anchors[n.Name.String()] = size
	case *ast.MappingNode:
		for _, v := range n.Values {
			add(v)
		}
	case *ast.MappingValueNode:
		add(n.Key)
		add(n.Value)
	case *ast.MappingKeyNode:
		add(n.Value)
	case *ast.SequenceNode:
		for _, v := range n.Values {
			add(v)
		}
	case *ast.TagNode:
		add(n.Value)
	case *ast.LiteralNode:
		size += len(n.Value.Value)
	default: // a single value
		size += len(n.GetToken().Value)
	}
	return size
}

// digits is a number that means the same to a person, to YAML and in JSON.
var digits = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)

// wholeNumbers are the fields of a manifest that hold a number. A test compares them with the types.
var wholeNumbers = map[string]bool{"version": true, "per_day_calls": true, "per_day_amount": true, "cooldown_seconds": true, "game_per_day_calls": true, "game_per_day_amount": true, "min": true, "max": true}

// whole tells whether text is a whole number that a manifest can hold, in digits only.
func whole(text string) bool {
	_, err := strconv.ParseInt(text, 10, 64)
	return err == nil && digits.MatchString(text)
}

// misread finds what the library reads as something else than what is written, without an error: 1.9 becomes 1
// where a whole number belongs, 017 becomes 15, the text 1.10 becomes 1.1, and a second document is left out. A
// limit would be another one than somebody typed. The library has read data already, so it is not broken.
func misread(data []byte) (out found) {
	wrong := func(t *token.Token, text string) {
		out.add("line %d: %.40s would be read as another value. Write a whole number in digits only, and text in quotes", t.Position.Line, strings.TrimSpace(text))
	}
	content, second := false, 0
	for _, t := range lexer.Tokenize(string(data)) {
		switch t.Type {
		case token.DocumentHeaderType, token.DocumentEndType:
			if content && second == 0 {
				second = t.Position.Line
			}
			continue
		case token.CommentType, token.DirectiveType:
			continue
		case token.IntegerType, token.FloatType, token.OctetIntegerType, token.HexIntegerType, token.BinaryIntegerType, token.InfinityType, token.NanType:
			if !whole(t.Value) {
				wrong(t, t.Value)
			}
		default:
		}
		if second > 0 {
			out.add("line %d: a second document starts here, and would be left out. Keep one manifest in a file", second)
			return out
		}
		content = true
	}

	// What is not written as a number, but stands where one belongs, and what is empty.
	f, err := parser.ParseBytes(data, 0)
	if err != nil {
		return out
	}
	anchors := map[string]ast.Node{}
	var walk func(ast.Node)
	walk = func(n ast.Node) {
		switch n := n.(type) {
		case *ast.AnchorNode:
			walk(n.Value)
			anchors[n.Name.String()] = n.Value
		case *ast.TagNode:
			walk(n.Value)
		case *ast.MappingNode:
			for _, v := range n.Values {
				walk(v)
			}
		case *ast.SequenceNode:
			for _, v := range n.Values {
				if _, empty := v.(*ast.NullNode); empty {
					out.add("line %d: a value in this list is empty. Write text in quotes", v.GetToken().Position.Line)
				}
				walk(v)
			}
		case *ast.MappingValueNode:
			walk(n.Value)
			switch n.Key.(type) {
			case *ast.MappingKeyNode, *ast.TagNode, *ast.AnchorNode, *ast.AliasNode: // its token is the mark, not the name
				out.add("line %d: write the name of a field as plain text, without ?, a tag, an anchor or an alias", n.Key.GetToken().Position.Line)
				return
			}
			if !wholeNumbers[n.Key.GetToken().Value] {
				return
			}
			at := n.Key.GetToken()
			switch v := single(n.Value, anchors).(type) {
			case *ast.StringNode:
				if !whole(v.Value) {
					wrong(at, v.Value)
				}
			case *ast.LiteralNode:
				wrong(at, v.Value.Value)
			case *ast.NullNode, nil:
				out.add("line %d: %s is empty. Write a number, or leave the line out", at.Position.Line, at.Value)
			}
		}
	}
	for _, d := range f.Docs {
		walk(d.Body)
	}
	return out
}

// single is the value behind anchors, tags and aliases.
func single(n ast.Node, anchors map[string]ast.Node) ast.Node {
	for range maxNesting {
		switch v := n.(type) {
		case *ast.AnchorNode:
			n = v.Value
		case *ast.TagNode:
			n = v.Value
		case *ast.AliasNode:
			n = anchors[v.Value.String()]
		default:
			return n
		}
	}
	return nil
}

// hasLongLine reports whether showing the lines around a mistake would be slow and of no use.
func hasLongLine(data []byte) bool {
	for line := range bytes.Lines(data) {
		if len(line) > maxLine {
			return true
		}
	}
	return false
}
