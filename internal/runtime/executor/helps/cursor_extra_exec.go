package helps

// Typed answers for Cursor's auxiliary exec requests, ported from OmniRoute
// cursorAgentProtobuf/extraExec.ts. Cursor sends these mid-turn (allowlist
// prechecks, hooks, the smart-mode classifier, ...) and blocks until each is
// answered; an unanswered one stalls the stream until the watchdog ends the turn.

// Auxiliary ExecServerMessage variants. Subagent (28) is handled in EncodeCursorExecRejection.
const (
	cursorExecListMcpResources        = 17
	cursorExecReadMcpResource         = 18
	cursorExecRecordScreen            = 21
	cursorExecComputerUse             = 22
	cursorExecExecuteHook             = 27
	cursorExecRedactedRead            = 29
	cursorExecForceBackgroundShell    = 30
	cursorExecForceBackgroundSubagent = 31
	cursorExecSubagentAwait           = 37
	cursorExecSmartModeClassifier     = 38
	cursorExecCanvasDiagnostics       = 40
	cursorExecShellAllowlistPrecheck  = 41
	cursorExecMcpAllowlistPrecheck    = 42
	cursorExecWebFetchAllowlistCheck  = 43
	cursorExecGitDiff                 = 44
	cursorExecConversationSearch      = 53
	cursorExecAgentStoreConflict      = 54
	cursorExecAdopt                   = 56
)

// cursorHookVariants are the ExecuteHook request kinds an empty response may answer.
var cursorHookVariants = map[int]bool{1: true, 2: true, 3: true, 4: true, 5: true, 6: true, 7: true, 8: true, 9: true, 11: true}

func decodeCursorExtraExec(ev *CursorExecEvent, variant []byte) {
	switch ev.Variant {
	case cursorExecReadMcpResource:
		ev.URL = pbString(variant, 2)
	case cursorExecRedactedRead, cursorExecCanvasDiagnostics:
		ev.Path = pbString(variant, 1)
	case cursorExecSubagentAwait, cursorExecAdopt:
		ev.AgentID = pbString(variant, 1)
	case cursorExecExecuteHook:
		fields, _ := pbDecode(variant)
		for _, f := range fields {
			if f.Num != 1 || f.Wire != pbLen {
				continue
			}
			inner, _ := pbDecode(f.Bytes)
			for _, h := range inner {
				if h.Wire == pbLen && cursorHookVariants[h.Num] {
					ev.HookField = h.Num
					return
				}
			}
			return
		}
	}
}

// encodeCursorExecThrow fails one exec with ExecClientControlMessage.throw, for
// requests whose result has no error member (git diff, unknown hooks).
func encodeCursorExecThrow(msgID uint64, reason string) []byte {
	return CursorConnectFrame(pbMessage(5, pbMessage(2, pbAppendUint(nil, 1, msgID), pbAppendString(nil, 2, reason))))
}

// encodeCursorExtraExecResult returns nil for variants it does not know.
func encodeCursorExtraExecResult(ev *CursorExecEvent) []byte {
	errorMsg := func(field int, text string) []byte { return pbMessage(field, pbAppendString(nil, 1, text)) }
	var result []byte
	switch ev.Variant {
	case cursorExecListMcpResources:
		// The proxy exposes MCP tools, never resources: an empty success.
		result = pbMessage(1)
	case cursorExecReadMcpResource:
		result = pbMessage(4, pbAppendString(nil, 1, ev.URL))
	case cursorExecRecordScreen:
		result = errorMsg(4, "Screen recording is unavailable in this client")
	case cursorExecComputerUse:
		result = errorMsg(2, "Computer use is unavailable in this client")
	case cursorExecExecuteHook:
		if ev.HookField == 0 {
			return encodeCursorExecThrow(ev.MsgID, "This Cursor operation is unavailable in this client")
		}
		// No hooks are installed: an empty response of the requested kind adds no decision.
		result = pbMessage(1, pbMessage(ev.HookField))
	case cursorExecRedactedRead:
		result = pbMessage(3, pbAppendString(nil, 1, ev.Path), pbAppendString(nil, 2, "Redacted file reads are unavailable in this client"))
	case cursorExecForceBackgroundShell, cursorExecForceBackgroundSubagent:
		// Status 2 is NOT_FOUND in both enums: nothing was started in the background.
		result = pbAppendUint(nil, 1, 2)
	case cursorExecSubagentAwait:
		result = pbMessage(3, pbAppendString(nil, 1, ev.AgentID))
	case cursorExecCanvasDiagnostics:
		result = pbMessage(2, pbAppendString(nil, 1, ev.Path), pbAppendString(nil, 2, "Canvas diagnostics are unavailable in this client"))
	case cursorExecShellAllowlistPrecheck, cursorExecMcpAllowlistPrecheck, cursorExecWebFetchAllowlistCheck:
		result = pbAppendUint(nil, 1, 0)
	case cursorExecGitDiff:
		// GetDiffResponse has no error member; throwing beats a fabricated empty diff.
		return encodeCursorExecThrow(ev.MsgID, "This Cursor operation is unavailable in this client")
	case cursorExecAdopt:
		result = append(pbAppendString(nil, 1, ev.AgentID), pbAppendString(nil, 5, "Adopting a subagent is unavailable in this client")...)
	case cursorExecSmartModeClassifier, cursorExecConversationSearch, cursorExecAgentStoreConflict:
		result = errorMsg(2, "This Cursor tool is unavailable in this client")
	default:
		return nil
	}
	return cursorExecClientMessage(ev.MsgID, ev.ExecID, ev.Variant, result)
}
