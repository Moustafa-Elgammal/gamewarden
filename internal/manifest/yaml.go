package manifest

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"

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
func decodeYAML(data []byte, m *Manifest) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("manifest: decode yaml: this document cannot be read (%v)", p)
		}
	}()
	if err := checkYAML(data); err != nil {
		return err
	}
	if err := yaml.UnmarshalWithOptions(data, m, yaml.Strict()); err != nil {
		return fmt.Errorf("manifest: decode yaml: %s", yaml.FormatError(err, false, !hasLongLine(data)))
	}
	return nil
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
var wholeNumbers = map[string]bool{"version": true, "per_day_calls": true, "per_day_amount": true, "cooldown_seconds": true, "min": true, "max": true}

// misread finds what the library reads as something else than what is written, without an error: 1.9 becomes 1
// where a whole number belongs, 017 becomes 15, the text 1.10 becomes 1.1, and a second document is left out. A
// limit would be another one than somebody typed.
func misread(data []byte) (out found) {
	tokens := lexer.Tokenize(string(data))
	kind := func(i int) token.Type {
		if i < 0 || i >= len(tokens) {
			return token.UnknownType
		}
		return tokens[i].Type
	}
	wrong := func(t *token.Token, text string) {
		out.add("line %d: %.40s would be read as another value. Write a whole number in digits only, and text in quotes", t.Position.Line, text)
	}
	anchors := map[string]string{} // the single values that have a name
	content, second := false, 0
	for i, t := range tokens {
		switch t.Type {
		case token.DocumentHeaderType, token.DocumentEndType:
			if content && second == 0 {
				second = t.Position.Line
			}
			continue
		case token.CommentType, token.DirectiveType:
			continue
		case token.IntegerType, token.FloatType, token.OctetIntegerType, token.HexIntegerType, token.BinaryIntegerType, token.InfinityType, token.NanType:
			if !digits.MatchString(t.Value) {
				wrong(t, t.Value)
			}
		case token.StringType, token.SingleQuoteType, token.DoubleQuoteType:
			switch {
			case kind(i-2) == token.AnchorType: // &name value
				anchors[tokens[i-1].Value] = t.Value
			case kind(i-1) == token.AliasType && kind(i-2) == token.MappingValueType && i >= 3 && wholeNumbers[tokens[i-3].Value]: // max: *name
				if text, ok := anchors[t.Value]; ok && !digits.MatchString(text) {
					wrong(t, text)
				}
			case kind(i-1) == token.MappingValueType && kind(i+1) != token.MappingValueType && i >= 2 && wholeNumbers[tokens[i-2].Value]: // max: "1.9"
				if !digits.MatchString(t.Value) {
					wrong(t, t.Value)
				}
			}
		default:
		}
		if second > 0 {
			out.add("line %d: a second document starts here, and would be left out. Keep one manifest in a file", second)
			return out
		}
		content = true
	}
	return out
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
