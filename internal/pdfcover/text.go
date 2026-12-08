package pdfcover

// visibleTextOps counts the text-showing operators in a content stream that
// draw visible glyphs. See scanContent.
func visibleTextOps(content []byte) int {
	n, _ := scanContent(content)
	return n
}

// scanContent reads a content stream for two things: how many text-showing
// operators draw visible glyphs, and the names of the XObjects it draws with
// Do. Text in render mode 3 (neither fill nor stroke) or 7 (clip only) is
// skipped: that is the invisible layer OCR lays over a scan, and a scanned
// cover carries it without having typeset text on top.
//
// The names matter because a page's resources are not what it draws. They
// may be inherited from the page tree, and some producers hang every page's
// scan off one shared dictionary, so only a Do says which picture is on the
// page.
//
// This is a tokenizer, not a parser. It needs only to tell operators from
// operands, which means stepping over strings, which may contain anything,
// and inline image data, which is binary.
func scanContent(content []byte) (n int, drawn []string) {
	var (
		mode     = 0   // current text render mode
		stack    []int // saved render modes, for q and Q
		overflow int   // q operators past maxSaveDepth, still owed a Q
		lastNum  = -1  // the most recent integer operand, for Tr
		lastName = ""  // the most recent name operand, for Do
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
			start := i
			for i < len(content) && !isSpace(content[i]) && !isDelim(content[i]) {
				i++
			}
			lastName = string(content[start:i])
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
				// Capped, so a stream of nothing but q cannot grow the stack
				// with its own length. Past the cap the mode is not saved,
				// but the count keeps Q in step.
				if len(stack) < maxSaveDepth {
					stack = append(stack, mode)
				} else {
					overflow++
				}
			case "Q":
				if overflow > 0 {
					overflow--
				} else if len(stack) > 0 {
					mode = stack[len(stack)-1]
					stack = stack[:len(stack)-1]
				}
			case "Tj", "TJ", "'", "\"":
				if mode != 3 && mode != 7 {
					n++
				}
			case "Do":
				if lastName != "" && len(drawn) < maxDrawn {
					drawn = append(drawn, lastName)
				}
			case "ID":
				i = skipInlineImage(content, i)
			}
			lastNum, lastName = -1, ""
		}
	}
	return n, drawn
}

// maxDrawn caps the XObject names one content stream contributes. A cover
// draws a handful; a hostile stream repeating Do must not grow the list
// without bound.
const maxDrawn = 256

// maxSaveDepth caps the saved graphics states tracked. Real content nests a
// few dozen deep at most.
const maxSaveDepth = 256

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
