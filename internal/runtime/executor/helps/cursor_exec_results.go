package helps

// Real results for Cursor's built-in tools, carrying what the CLIENT produced,
// ported from OmniRoute cursorAgentProtobuf/execResults.ts and toolOutputLimit.ts.
//
// These exist because bridging a built-in exec to a declared client tool while
// telling Cursor the exec was *rejected* makes the model believe its own tool
// never ran: it retries the same step on the next turn, which is how an agent
// ends up reading a missing file in a loop. Feeding the client's output back as
// the exec's success closes the loop the way Cursor's own CLI does.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Size caps Cursor applies to tool results the agent host sends back.
const (
	// CursorMCPTextMaxBytes is below Cursor's 40000-byte inline MCP text limit, with room for its envelope.
	CursorMCPTextMaxBytes = 38_000
	// CursorReadContentMaxBytes is below Cursor's 100000-character ReadSuccess content limit.
	CursorReadContentMaxBytes = 95_000

	cursorNoticeReserveBytes = 512
	// Clients cap a read without a limit at this many lines (OpenCode; Claude Code
	// when the file is over its size budget), so a result of exactly this size may have been cut.
	cursorClientDefaultReadLines = 2000
	// CursorExecMiniSweBash is the exec variant sharing ShellArgs with shell_args.
	CursorExecMiniSweBash = 52
	// cursorECMMiniSweBashResult is ExecClientMessage.mini_swe_agent_bash_result.
	cursorECMMiniSweBashResult = 55
)

var (
	cursorLineNumberRe     = regexp.MustCompile(`^\s*(\d+)(?::|\||→|\t)`)
	cursorStatedFileLength = regexp.MustCompile(`\bThe file has (\d+) lines\b`)
)

// FitCursorToolOutput trims a tool result under maxBytes on a line boundary and names the line
// the result stops at so the model can continue from there. Cursor cuts oversized inline results
// without saying where, which makes models guess offsets and re-read.
func FitCursorToolOutput(text string, maxBytes int) (string, bool) {
	totalBytes := len(text)
	if totalBytes <= maxBytes {
		return text, false
	}
	lines := strings.Split(text, "\n")
	budget := maxBytes - cursorNoticeReserveBytes
	keptBytes, kept := 0, 0
	for kept < len(lines) {
		next := len(lines[kept])
		if kept > 0 {
			next++
		}
		if keptBytes+next > budget {
			break
		}
		keptBytes += next
		kept++
	}
	if kept == 0 {
		head := lines[0]
		if len(head) > budget {
			head = head[:budget]
		}
		// Drop a multi-byte character split at the boundary.
		for len(head) > 0 && !utf8.ValidString(head) {
			head = head[:len(head)-1]
		}
		notice := fmt.Sprintf("\n\n[Output truncated by the router: the first line alone is longer than Cursor's %d-byte limit for a tool result, so only its first %d of %d bytes are shown. Request a narrower result to see the rest.]", maxBytes, len(head), totalBytes)
		return head + notice, true
	}
	body := strings.Join(lines[:kept], "\n")
	size := fmt.Sprintf("first %d of %d lines, %d of %d bytes, because Cursor accepts at most %d bytes per tool result", kept, len(lines), keptBytes, totalBytes, maxBytes)
	var notice string
	if m := cursorLineNumberRe.FindStringSubmatch(lines[kept-1]); m != nil {
		n, _ := strconv.Atoi(m[1])
		notice = fmt.Sprintf("\n\n[Output truncated by the router: this result ends at line %d (%s). The remaining lines were not sent. To see them, continue from line %d, e.g. read again starting at that line with a smaller limit.]", n, size, n+1)
	} else {
		notice = fmt.Sprintf("\n\n[Output truncated by the router: showing the %s. The remaining lines were not sent. To see them, request the part after line %d of this output or a narrower result.]", size, kept)
	}
	return body + notice, true
}

// CursorReadRange carries the client's applied offset/limit so the result is not re-ranged.
type CursorReadRange struct {
	Offset *int64
	Limit  *int64
}

// shapeHeldRead decides total_lines and whether the file may continue past what the client
// returned. Cursor renders reads against total_lines and rejects an offset past it; the proxy
// only sees the lines the client returned.
func shapeHeldRead(content string, rang *CursorReadRange) (string, int) {
	lines := 0
	if content != "" {
		lines = strings.Count(content, "\n") + 1
	}
	if m := cursorStatedFileLength.FindStringSubmatch(content); m != nil {
		n, _ := strconv.Atoi(m[1])
		return content, n
	}
	first := int64(1)
	if rang != nil && rang.Offset != nil && *rang.Offset > 1 {
		first = *rang.Offset
	}
	last := first - 1 + int64(lines)
	mayContinue := false
	if rang != nil && rang.Limit != nil {
		mayContinue = int64(lines) >= *rang.Limit
	} else {
		mayContinue = lines == cursorClientDefaultReadLines
	}
	if !mayContinue {
		return content, int(last)
	}
	note := fmt.Sprintf("\n\n[The client returned lines %d-%d and did not report the file length, so the file may continue after line %d. To see more, read from line %d.]", first, last, last, last+1)
	return content + note, int(last)
}

// EncodeCursorExecReadSuccess answers a held exec_read with the client tool's output.
func EncodeCursorExecReadSuccess(msgID uint64, execID, path, content string, rang *CursorReadRange) []byte {
	shaped, totalLines := shapeHeldRead(content, rang)
	fitted, truncated := FitCursorToolOutput(shaped, CursorReadContentMaxBytes)
	var parts []byte
	parts = pbAppendString(parts, 1, path)
	parts = pbAppendString(parts, 2, fitted)
	parts = pbAppendUint(parts, 3, uint64(totalLines))
	parts = pbAppendUint(parts, 4, uint64(len(content)))
	if truncated {
		parts = pbAppendUint(parts, 6, 1)
	}
	if rang != nil {
		// The client already cut the requested offset/limit. Without this flag
		// Cursor applies the range again, so the model receives nothing and keeps reading.
		parts = pbAppendUint(parts, 8, 1)
	}
	return cursorExecClientMessage(msgID, execID, CursorExecRead, pbMessage(1, parts))
}

// LooksLikeCursorFileNotFound maps a client tool's textual answer onto the typed variant.
// Deliberately narrow: only the unambiguous missing-file phrasings agent harnesses emit.
func LooksLikeCursorFileNotFound(content string) bool {
	head := content
	if len(head) > 200 {
		head = head[:200]
	}
	head = strings.ToLower(head)
	return strings.HasPrefix(head, "file not found") ||
		strings.Contains(head, "enoent") ||
		strings.Contains(head, "no such file or directory")
}

// EncodeCursorExecReadFileNotFound answers a held read of a missing file with the typed
// file_not_found, instead of success whose content is the literal text "File not found".
func EncodeCursorExecReadFileNotFound(msgID uint64, execID, path string) []byte {
	return cursorExecClientMessage(msgID, execID, CursorExecRead, pbMessage(4, pbAppendString(nil, 1, path)))
}

// cursorGrepMatch is one recognized content match.
type cursorGrepMatch struct {
	line int
	text string
}

// EncodeCursorExecGrepSuccess encodes the client grep output as workspace_results.
// Only recognized matches are encoded; a summary is never fabricated into a match at line zero.
func EncodeCursorExecGrepSuccess(msgID uint64, execID, pattern, path, output, outputMode string) []byte {
	fileSearch := outputMode == "files_with_matches" || (outputMode == "" && strings.TrimSpace(pattern) == "")
	mode := outputMode
	if mode == "" {
		if fileSearch {
			mode = "files_with_matches"
		} else {
			mode = "content"
		}
	}
	if mode != "files_with_matches" && mode != "content" && mode != "count" {
		return cursorExecClientMessage(msgID, execID, CursorExecGrep, pbMessage(2, pbAppendString(nil, 1, "Unsupported grep output mode")))
	}
	byFile := map[string][]cursorGrepMatch{}
	var fileOrder []string
	addFile := func(f string) {
		if _, ok := byFile[f]; !ok {
			fileOrder = append(fileOrder, f)
			byFile[f] = nil
		}
	}
	lineNumber := func(value string) (int, bool) {
		if value == "" || len(value) > 10 {
			return 0, false
		}
		for _, c := range value {
			if c < '0' || c > '9' {
				return 0, false
			}
		}
		n, err := strconv.Atoi(value)
		return n, err == nil
	}
	currentFile := ""
	recognized := false
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "Found ") || line == "No matches found" || line == "No files found" {
			recognized = true
			continue
		}
		if strings.HasPrefix(line, "Line ") && currentFile != "" {
			if colon := strings.Index(line[5:], ":"); colon >= 0 {
				if number, ok := lineNumber(line[5 : 5+colon]); ok {
					byFile[currentFile] = append(byFile[currentFile], cursorGrepMatch{line: number, text: strings.TrimLeft(line[5+colon+1:], " \t")})
					recognized = true
					continue
				}
			}
		}
		if strings.HasSuffix(line, ":") && !strings.HasPrefix(line, "Line ") {
			currentFile = strings.TrimSuffix(line, ":")
			addFile(currentFile)
			recognized = true
			continue
		}
		// Raw ripgrep path:line:text, including paths with a Windows drive colon.
		matched := false
		for colon := strings.Index(line, ":"); colon >= 0; {
			next := strings.Index(line[colon+1:], ":")
			if next < 0 {
				break
			}
			next += colon + 1
			number, ok := lineNumber(line[colon+1 : next])
			if ok && colon > 0 {
				file := line[:colon]
				addFile(file)
				byFile[file] = append(byFile[file], cursorGrepMatch{line: number, text: line[next+1:]})
				recognized = true
				matched = true
				break
			}
			n2 := strings.Index(line[colon+1:], ":")
			if n2 < 0 {
				break
			}
			colon = colon + 1 + n2
		}
		if matched {
			continue
		}
		if fileSearch && (strings.HasPrefix(line, "/") || !strings.Contains(line, " ")) {
			addFile(line)
			recognized = true
		}
	}
	if strings.TrimSpace(output) != "" && !recognized {
		return cursorExecClientMessage(msgID, execID, CursorExecGrep, pbMessage(2, pbAppendString(nil, 1, "Unrecognized grep result format")))
	}

	totalMatches := 0
	var matchedFiles []string
	for _, f := range fileOrder {
		if len(byFile[f]) > 0 {
			matchedFiles = append(matchedFiles, f)
			totalMatches += len(byFile[f])
		}
	}
	var union []byte
	switch {
	case fileSearch:
		var filesPart []byte
		for _, f := range fileOrder {
			filesPart = pbAppendString(filesPart, 1, f)
		}
		filesPart = pbAppendUint(filesPart, 2, uint64(len(fileOrder)))
		union = pbMessage(2, filesPart)
	case mode == "count":
		var countPart []byte
		for _, f := range matchedFiles {
			var entry []byte
			entry = pbAppendString(entry, 1, f)
			entry = pbAppendUint(entry, 2, uint64(len(byFile[f])))
			countPart = append(countPart, pbMessage(1, entry)...)
		}
		countPart = pbAppendUint(countPart, 2, uint64(len(matchedFiles)))
		countPart = pbAppendUint(countPart, 3, uint64(totalMatches))
		union = pbMessage(1, countPart)
	default:
		var contentPart []byte
		for _, f := range matchedFiles {
			var fileMatch []byte
			fileMatch = pbAppendString(fileMatch, 1, f)
			for _, m := range byFile[f] {
				var cm []byte
				cm = pbAppendUint(cm, 1, uint64(m.line))
				cm = pbAppendString(cm, 2, m.text)
				fileMatch = append(fileMatch, pbMessage(2, cm)...)
			}
			contentPart = append(contentPart, pbMessage(1, fileMatch)...)
		}
		contentPart = pbAppendUint(contentPart, 3, uint64(totalMatches))
		union = pbMessage(3, contentPart)
	}
	mapKey := path
	if mapKey == "" && len(fileOrder) > 0 {
		if idx := strings.LastIndex(fileOrder[0], "/"); idx >= 0 {
			mapKey = fileOrder[0][:idx]
		}
	}
	var ws []byte
	ws = pbAppendString(ws, 1, mapKey)
	ws = append(ws, pbMessage(2, union)...)
	var success []byte
	success = pbAppendString(success, 1, pattern)
	success = pbAppendString(success, 2, path)
	success = pbAppendString(success, 3, mode)
	success = append(success, pbMessage(4, ws)...)
	return cursorExecClientMessage(msgID, execID, CursorExecGrep, pbMessage(1, success))
}

// EncodeCursorExecLsSuccess encodes the client listing as a one-level directory tree.
func EncodeCursorExecLsSuccess(msgID uint64, execID, path, output string) []byte {
	var node []byte
	node = pbAppendString(node, 1, path)
	numFiles := 0
	for _, raw := range strings.Split(output, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "Found ") || line == "No files found" {
			continue
		}
		base := line
		if idx := strings.LastIndexAny(base, "/\\"); idx >= 0 {
			base = base[idx+1:]
		}
		if base == "" {
			continue
		}
		node = append(node, pbMessage(3, pbAppendString(nil, 1, base))...)
		numFiles++
	}
	node = pbAppendUint(node, 4, 1)
	node = pbAppendUint(node, 6, uint64(numFiles))
	return cursorExecClientMessage(msgID, execID, CursorExecLs, pbMessage(1, pbMessage(1, node)))
}

// EncodeCursorExecShellSuccess answers a held shell exec with the client command output.
func EncodeCursorExecShellSuccess(msgID uint64, execID, command, workingDir, stdout string, resultField int) []byte {
	if resultField == 0 {
		resultField = CursorExecShell
	}
	var success []byte
	success = pbAppendString(success, 1, command)
	success = pbAppendString(success, 2, workingDir)
	success = pbAppendUint(success, 3, 0)
	success = pbAppendString(success, 5, stdout)
	return cursorExecClientMessage(msgID, execID, resultField, pbMessage(1, success))
}

// EncodeCursorExecShellStreamResult answers a shell_stream exec with start, stdout, exit and the
// mandatory ExecClientControlMessage.stream_close terminator.
func EncodeCursorExecShellStreamResult(msgID uint64, execID, stdout, workingDir string) []byte {
	start := cursorExecClientMessage(msgID, execID, CursorExecShellStream, pbMessage(4))
	out := cursorExecClientMessage(msgID, execID, CursorExecShellStream, pbMessage(1, pbAppendString(nil, 1, stdout)))
	var exitBody []byte
	exitBody = pbAppendUint(exitBody, 1, 0)
	exitBody = pbAppendString(exitBody, 2, workingDir)
	exit := cursorExecClientMessage(msgID, execID, CursorExecShellStream, pbMessage(3, exitBody))
	close := CursorConnectFrame(pbMessage(5, pbMessage(1, pbAppendUint(nil, 1, msgID))))
	result := append(start, out...)
	result = append(result, exit...)
	return append(result, close...)
}

// EncodeCursorExecWriteSuccess answers a held write with path, line and byte counts. The file
// text is echoed only when Cursor explicitly asked for read-back.
func EncodeCursorExecWriteSuccess(msgID uint64, execID, path, fileText string, returnContent bool) []byte {
	var success []byte
	success = pbAppendString(success, 1, path)
	lines := 0
	if fileText != "" {
		lines = strings.Count(fileText, "\n") + 1
	}
	success = pbAppendUint(success, 2, uint64(lines))
	success = pbAppendUint(success, 3, uint64(len(fileText)))
	if returnContent {
		success = pbAppendString(success, 4, fileText)
	}
	return cursorExecClientMessage(msgID, execID, CursorExecWrite, pbMessage(1, success))
}

// EncodeCursorExecWriteError reports a failed client write.
func EncodeCursorExecWriteError(msgID uint64, execID, path string) []byte {
	var body []byte
	body = pbAppendString(body, 1, path)
	body = pbAppendString(body, 2, "Client write failed. Read the file and use Edit for existing content.")
	return cursorExecClientMessage(msgID, execID, CursorExecWrite, pbMessage(5, body))
}

// EncodeCursorExecFetchSuccess answers a held fetch with the client-retrieved content.
func EncodeCursorExecFetchSuccess(msgID uint64, execID, url, content string) []byte {
	var success []byte
	success = pbAppendString(success, 1, url)
	success = pbAppendString(success, 2, content)
	success = pbAppendUint(success, 3, 200)
	success = pbAppendString(success, 4, "text/plain")
	return cursorExecClientMessage(msgID, execID, CursorExecFetch, pbMessage(1, success))
}

// CursorHeldExecVariant reports whether a bridged exec of this variant can be answered with the
// client tool result on the same stream. Background shell, delete, diagnostics and MCP are not
// held (OmniRoute heldExecKind parity).
func CursorHeldExecVariant(variant int) bool {
	switch variant {
	case CursorExecRead, CursorExecWrite, CursorExecGrep, CursorExecLs, CursorExecFetch,
		CursorExecShell, CursorExecShellStream, CursorExecMiniSweBash:
		return true
	default:
		return false
	}
}

// CursorPendingBuiltinExecFromEvent captures the exec data needed to encode the typed result.
func CursorPendingBuiltinExecFromEvent(ev *CursorExecEvent) CursorPendingBuiltinExec {
	call := CursorPendingBuiltinExec{
		MsgID: ev.MsgID, ExecID: ev.ExecID, Variant: ev.Variant,
		Path: ev.Path, Command: ev.Command, WorkingDir: ev.WorkingDir,
		FileText: ev.FileText, Pattern: ev.Pattern, OutputMode: ev.OutputMode, URL: ev.URL,
		ReturnFileContentAfterWrite: ev.ReturnFileContentAfterWrite,
	}
	if ev.Variant == CursorExecRead && (ev.Offset != nil || ev.Limit != nil) {
		call.ReadRange = &CursorReadRange{Offset: ev.Offset, Limit: ev.Limit}
	}
	return call
}
