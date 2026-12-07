package pdfcover

// visibleTextOps counts the text-showing operators in a content stream that
// draw visible glyphs. Text in render mode 3 (neither fill nor stroke) or 7
// (clip only) is skipped: that is the invisible layer OCR lays over a scan,
// and a scanned cover carries it without having typeset text on top.
//
// This is a tokenizer, not a parser. It needs only to tell operators from
// operands, which means stepping over strings, which may contain anything,
// and inline image data, which is binary.
func visibleTextOps(content []byte) int {
	var (
		n       int
		mode    = 0   // current text render mode
		stack   []int // saved render modes, for q and Q
		lastNum = -1  // the most recent integer operand, for Tr
	)
	i := 0
	for i < len(content) {
		c := content[i]
		switch {
		case isSpace(c):
			i++
		case c == '%':
			for i < len(content) && content[i] != '\n' && content[i] != '\r' {
				i++
			}
		case c == '(':
			i = skipLiteral(content, i)
		case c == '<' && i+1 < len(content) && content[i+1] == '<':
			i += 2
		case c == '>' && i+1 < len(content) && content[i+1] == '>':
			i += 2
		case c == '<':
			for i < len(content) && content[i] != '>' {
				i++
			}
			i++
		case c == '[' || c == ']' || c == '{' || c == '}':
			i++
		case c == '/':
			i++
			for i < len(content) && !isSpace(content[i]) && !isDelim(content[i]) {
				i++
			}
		default:
			start := i
			for i < len(content) && !isSpace(content[i]) && !isDelim(content[i]) {
				i++
			}
			if i == start {
				i++ // a stray delimiter
				continue
			}
			tok := string(content[start:i])
			if v, ok := smallInt(tok); ok {
				lastNum = v
				continue
			}
			switch tok {
			case "Tr":
				mode = lastNum
			case "q":
				stack = append(stack, mode)
			case "Q":
				if len(stack) > 0 {
					mode = stack[len(stack)-1]
					stack = stack[:len(stack)-1]
				}
			case "Tj", "TJ", "'", "\"":
				if mode != 3 && mode != 7 {
					n++
				}
			case "ID":
				i = skipInlineImage(content, i)
			}
			lastNum = -1
		}
	}
	return n
}

// skipLiteral steps over a (string), which may nest parentheses and escape
// them, and returns the index after its closing parenthesis.
func skipLiteral(b []byte, i int) int {
	depth := 0
	for i < len(b) {
		switch b[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return i
}

// skipInlineImage steps over the binary data after ID, to the EI that ends
// it: EI preceded and followed by whitespace.
func skipInlineImage(b []byte, i int) int {
	for j := i + 1; j+2 < len(b); j++ {
		if isSpace(b[j]) && b[j+1] == 'E' && b[j+2] == 'I' &&
			(j+3 == len(b) || isSpace(b[j+3])) {
			return j + 3
		}
	}
	return len(b)
}

func smallInt(tok string) (int, bool) {
	if len(tok) == 0 || len(tok) > 4 {
		return 0, false
	}
	v := 0
	for i := 0; i < len(tok); i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return 0, false
		}
		v = v*10 + int(tok[i]-'0')
	}
	return v, true
}

func isSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0
}

func isDelim(c byte) bool {
	switch c {
	case '(', ')', '<', '>', '[', ']', '{', '}', '/', '%':
		return true
	}
	return false
}
