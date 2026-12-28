package herdrtranscript

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	reSystemNoticeWrap     = re(`(?s)^<system-notice>\s*(.*?)\s*</system-notice>$`)
	reIRCWrap              = re(`(?s)^<irc>\s*(.*?)\s*</irc>$`)
	reIRCFrom              = lazyre.New("^Incoming IRC message from agent `([^`]+)`[^\\n]*:")
	reHarnessEscaped       = re(`(?i)&lt;(\s*/?\s*(?:irc|system-[a-z][a-z-]*))([^a-zA-Z0-9_-]|$)`)
	reAsyncSingleHead      = re(`^Background job (\S+)(?: \(([^\n]+)\))? has completed\.$`)
	reAsyncSingleMultiHead = re(`(?s)^Background job (\S+) \((.*?)\) has completed\.(?:\r?\n|$)`)
	reAsyncMultiHead       = re(`^── Job (\S+)(?: \(([^\n]+)\))? ──$`)
	reIdleLine             = re(`^\S+ is now idle — message it via `)
	reAgentURLLine         = re(`^Agent:\s*(?:agent|history)://`)
)

func piCustomStr(o *jsonx.Object, key string) string {
	if o == nil {
		return ""
	}
	s, _ := o.Val(key).(string)
	return s
}

func piCustomInt(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return int64(math.Trunc(f)), true
}

func truncateInline(s string, n int) string {
	units := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if units+w > n {
			return s[:i] + "…"
		}
		units += w
	}
	return s
}

func piFirstNonEmpty(candidates ...string) string {
	for _, c := range candidates {
		s := truncateInline(strings.ReplaceAll(collapse(c), `"`, `'`), 200)
		if s != "" {
			return s
		}
	}
	return ""
}

func unescapeHarnessTags(s string) string {
	return reHarnessEscaped.ReplaceAllString(s, "<$1$2")
}

func unwrapSystemNotice(raw string) string {
	trimmed := trim(raw)
	if m := reSystemNoticeWrap.FindStringSubmatch(trimmed); m != nil {
		return trim(m[1])
	}
	return trimmed
}

func isoFromDuration(endISO string, durationMs any) string {
	dur, ok := durationMs.(float64)
	if endISO == "" || !ok || math.IsNaN(dur) || math.IsInf(dur, 0) || dur <= 0 {
		return ""
	}
	tm, err := time.Parse(time.RFC3339Nano, endISO)
	if err != nil {
		return ""
	}
	start := math.Trunc(float64(tm.UnixMilli()) - dur)
	if math.Abs(start) > 8.64e15 {
		return ""
	}
	s, err := jsISOString(start)
	if err != nil {
		return ""
	}
	return s
}

func isoFromEpochMs(v any) string {
	ms, ok := v.(float64)
	if !ok || math.IsNaN(ms) || math.IsInf(ms, 0) || ms <= 0 || math.Abs(ms) > 8.64e15 {
		return ""
	}
	s, err := jsISOString(math.Trunc(ms))
	if err != nil {
		return ""
	}
	return s
}

func piBaseName(p string) string {
	end := len(p)
	for end > 0 && (p[end-1] == '/' || p[end-1] == '\\') {
		end--
	}
	s := p[:end]
	slash := max(strings.LastIndexByte(s, '/'), strings.LastIndexByte(s, '\\'))
	if slash >= 0 {
		return s[slash+1:]
	}
	return s
}

func stripTrailingAgentBoilerplate(text string) string {
	lines := strings.Split(text, "\n")
	end := len(lines)
	for end > 0 {
		l := trim(strings.TrimSuffix(lines[end-1], "\r"))
		if l == "" || reIdleLine.MatchString(l) || reAgentURLLine.MatchString(l) {
			end--
			continue
		}
		break
	}
	return trim(strings.Join(lines[:end], "\n"))
}

type asyncSection struct {
	jobID       string
	headerLabel string
	body        string
}

func stripResumeLead(body string) string {
	const lead = "Resume your work using the result below."
	if body == lead {
		return ""
	}
	if strings.HasPrefix(body, lead+"\r\n") {
		return trim(body[len(lead)+2:])
	}
	if strings.HasPrefix(body, lead+"\n") {
		return trim(body[len(lead)+1:])
	}
	return trim(body)
}

func splitAsyncSections(rawText string) []asyncSection {
	unwrapped := unwrapSystemNotice(rawText)
	rawLines := strings.Split(unwrapped, "\n")
	type acc struct {
		jobID       string
		headerLabel string
		lines       []string
	}
	var multi []acc
	for _, rawLine := range rawLines {
		line := strings.TrimSuffix(rawLine, "\r")
		if m := reAsyncMultiHead.FindStringSubmatch(line); m != nil {
			lbl := ""
			if m[2] != "" {
				lbl = unescapeHarnessTags(m[2])
			}
			multi = append(multi, acc{jobID: m[1], headerLabel: lbl})
		} else if len(multi) > 0 {
			multi[len(multi)-1].lines = append(multi[len(multi)-1].lines, rawLine)
		}
	}
	if len(multi) > 0 {
		out := make([]asyncSection, len(multi))
		for i, s := range multi {
			out[i] = asyncSection{jobID: s.jobID, headerLabel: s.headerLabel, body: trim(strings.Join(s.lines, "\n"))}
		}
		return out
	}
	if len(rawLines) > 0 {
		first := strings.TrimSuffix(rawLines[0], "\r")
		if m := reAsyncSingleHead.FindStringSubmatch(first); m != nil {
			lbl := ""
			if m[2] != "" {
				lbl = unescapeHarnessTags(m[2])
			}
			return []asyncSection{{
				jobID:       m[1],
				headerLabel: lbl,
				body:        stripResumeLead(strings.Join(rawLines[1:], "\n")),
			}}
		}
		if strings.HasPrefix(unwrapped, "Background job ") {
			if loc := reAsyncSingleMultiHead.FindStringSubmatchIndex(unwrapped); loc != nil {
				return []asyncSection{{
					jobID:       unwrapped[loc[2]:loc[3]],
					headerLabel: unescapeHarnessTags(unwrapped[loc[4]:loc[5]]),
					body:        stripResumeLead(unwrapped[loc[1]:]),
				}}
			}
		}
	}
	return []asyncSection{{body: unwrapped}}
}

func findTagOpen(s, tag string) (openStart, openEnd int, ok bool) {
	prefix := "<" + tag
	from := 0
	for from < len(s) {
		rel := strings.Index(s[from:], prefix)
		if rel < 0 {
			return 0, 0, false
		}
		idx := from + rel
		after := idx + len(prefix)
		if after < len(s) {
			ch := s[after]
			if ch == '>' || ch == ' ' || ch == '\t' || ch == '\n' || ch == '\r' {
				gtRel := strings.IndexByte(s[after:], '>')
				if gtRel < 0 {
					return 0, 0, false
				}
				return idx, after + gtRel, true
			}
		}
		from = after
	}
	return 0, 0, false
}

func extractXMLSection(s, tag string, useLastClose bool) string {
	_, openEnd, ok := findTagOpen(s, tag)
	if !ok {
		return ""
	}
	start := openEnd + 1
	closeTag := "</" + tag + ">"
	var closeIdx int
	if useLastClose {
		closeIdx = strings.LastIndex(s, closeTag)
	} else {
		rel := strings.Index(s[start:], closeTag)
		if rel < 0 {
			return ""
		}
		closeIdx = start + rel
	}
	if closeIdx < start {
		return ""
	}
	return trim(s[start:closeIdx])
}

type parsedTaskResult struct {
	agent  string
	status string
	model  string
	report string
}

func parseTaskResult(body string) parsedTaskResult {
	openStart, openEnd, ok := findTagOpen(body, "task-result")
	closeIdx := -1
	if ok {
		closeIdx = strings.LastIndex(body, "</task-result>")
	}
	if !ok || closeIdx <= openEnd {
		return parsedTaskResult{
			report: trim(stripANSI(unescapeHarnessTags(stripTrailingAgentBoilerplate(body)))),
		}
	}
	attrStr := body[openStart+len("<task-result") : openEnd]
	attrs := map[string]string{}
	for _, a := range reAttr.FindAllStringSubmatch(attrStr, -1) {
		attrs[a[1]] = a[2]
	}
	inner := body[openEnd+1 : closeIdx]
	abortReason := extractXMLSection(inner, "abort-reason", false)
	errText := extractXMLSection(inner, "error", false)
	output := extractXMLSection(inner, "output", true)
	if output == "" {
		output = extractXMLSection(inner, "preview", true)
	}
	mergeSummary := extractXMLSection(inner, "merge-summary", false)
	handedOff := extractXMLSection(inner, "handed-off-jobs", false)

	var parts []string
	if abortReason != "" {
		parts = append(parts, "Aborted: "+abortReason)
	}
	if errText != "" {
		parts = append(parts, "Error: "+errText)
	}
	emptyNoOutput := output == "(no output)" || strings.HasPrefix(output, "(no output) after ")
	if output != "" && !((abortReason != "" || errText != "") && emptyNoOutput) {
		parts = append(parts, output)
	}
	if mergeSummary != "" {
		parts = append(parts, "Merge summary:\n"+mergeSummary)
	}
	if handedOff != "" {
		parts = append(parts, "Handed-off jobs:\n"+handedOff)
	}

	after := stripTrailingAgentBoilerplate(body[closeIdx+len("</task-result>"):])
	if strings.HasPrefix(after, "Structured output:") {
		parts = append(parts, after)
	}

	return parsedTaskResult{
		agent:  trim(attrs["agent"]),
		status: trim(attrs["status"]),
		model:  trim(attrs["model"]),
		report: trim(stripANSI(unescapeHarnessTags(strings.Join(parts, "\n\n")))),
	}
}

func piImagesVal(images []Image) any {
	if len(images) == 0 {
		return undef
	}
	return images
}

func piErrorVal(failed bool) any {
	if failed {
		return true
	}
	return undef
}

func asyncResultItems(uuid, tm, rawText string, images []Image, details *jsonx.Object) []*Item {
	sections := splitAsyncSections(rawText)
	var jobs []*jsonx.Object
	if details != nil {
		if arr, ok := details.Val("jobs").([]any); ok {
			for _, j := range arr {
				if o, ok := jsonx.AsObject(j); ok {
					jobs = append(jobs, o)
				}
			}
		}
	}
	if len(jobs) == 0 && details != nil && piCustomStr(details, "jobId") != "" {
		jobs = []*jsonx.Object{details}
	}
	if len(jobs) == 0 && len(sections) > 0 && sections[0].jobID != "" {
		for _, s := range sections {
			jobs = append(jobs, obj("jobId", s.jobID))
		}
	}
	if len(jobs) == 0 {
		return nil
	}

	used := map[int]bool{}
	matchSection := func(jobID string, idx int) asyncSection {
		if len(sections) == len(jobs) {
			return sections[idx]
		}
		if jobID != "" {
			for i, s := range sections {
				if !used[i] && s.jobID == jobID {
					used[i] = true
					return s
				}
			}
		}
		if idx < len(sections) && !used[idx] {
			used[idx] = true
			return sections[idx]
		}
		return asyncSection{}
	}

	var out []*Item
	for idx, j := range jobs {
		jobID := piCustomStr(j, "jobId")
		section := matchSection(jobID, idx)
		typ := piCustomStr(j, "type")
		if typ == "" {
			if strings.Contains(section.body, "<task-result") {
				typ = "task"
			} else if section.headerLabel != "" {
				typ = "bash"
			}
		}
		status := piCustomStr(j, "status")
		exitCode, hasExit := piCustomInt(j.Val("exitCode"))
		startedAt := isoFromDuration(tm, j.Val("durationMs"))
		itemID := uuid
		if idx > 0 {
			itemID = uuid + ":" + strconv.Itoa(idx)
		}
		var imgs []Image
		if idx == 0 && len(images) > 0 {
			imgs = images
		}

		if typ == "task" {
			parsed := parseTaskResult(section.body)
			if status == "" && parsed.status != "" {
				lower := strings.ToLower(parsed.status)
				if lower == "cancelled" || lower == "aborted" {
					status = "cancelled"
				} else if strings.Contains(lower, "fail") || strings.Contains(lower, "error") {
					status = "failed"
				}
			}
			failed := status == "failed" || (hasExit && exitCode != 0)
			cancelled := !failed && status == "cancelled"
			verb := "finished"
			if failed {
				if hasExit {
					verb = "failed (exit code " + strconv.FormatInt(exitCode, 10) + ")"
				} else {
					verb = "failed"
				}
			} else if cancelled {
				verb = "stopped"
			}
			name := piFirstNonEmpty(piCustomStr(j, "agentId"), jobID, piCustomStr(j, "label"), "subagent")
			inObj := jsonx.NewObject()
			if parsed.agent != "" {
				inObj.Set("agent", truncate(parsed.agent, 4000))
			}
			if parsed.model != "" {
				inObj.Set("model", truncate(parsed.model, 4000))
			}
			var inVal any = undef
			if len(inObj.Keys()) > 0 {
				inVal = inObj
			}
			tid := jobID
			if tid == "" {
				tid = piCustomStr(j, "agentId")
			}
			if tid == "" {
				tid = itemID
			}
			tool := newTool(
				"id", tid,
				"name", "Agent",
				"input", inVal,
				"result", orUndef(truncateResult(parsed.report, 6000)),
				"result_images", piImagesVal(imgs),
				"is_error", piErrorVal(failed),
				"done", true,
				"started_at", orUndef(startedAt),
			)
			out = append(out, &Item{ID: itemID, Kind: "notice", Time: tm, Text: `Agent "` + name + `" ` + verb, Tool: tool})
			continue
		}

		failed := status == "failed" || (hasExit && exitCode != 0)
		cancelled := !failed && status == "cancelled"
		verb := "completed"
		if failed {
			if hasExit {
				verb = "failed (exit code " + strconv.FormatInt(exitCode, 10) + ")"
			} else {
				verb = "failed"
			}
		} else if cancelled {
			verb = "stopped"
		}
		output := trim(stripANSI(unescapeHarnessTags(stripTrailingAgentBoilerplate(section.body))))

		tid := jobID
		if tid == "" {
			tid = itemID
		}
		if typ == "bash" {
			title := piFirstNonEmpty(piCustomStr(j, "intent"), piCustomStr(j, "label"), jobID, "bash")
			command := section.headerLabel
			if command == "" {
				command = piCustomStr(j, "label")
			}
			command = trim(command)
			var inVal any = undef
			if command != "" {
				inVal = obj("command", truncate(command, 4000))
			}
			tool := newTool(
				"id", tid,
				"name", "Bash",
				"input", inVal,
				"result", orUndef(truncateResult(output, 6000)),
				"result_images", piImagesVal(imgs),
				"is_error", piErrorVal(failed),
				"done", true,
				"started_at", orUndef(startedAt),
			)
			out = append(out, &Item{ID: itemID, Kind: "notice", Time: tm, Text: `Background command "` + title + `" ` + verb, Tool: tool})
			continue
		}

		title := piFirstNonEmpty(piCustomStr(j, "intent"), piCustomStr(j, "label"), jobID, "job")
		toolName := "Task"
		if typ == "eval" {
			toolName = "Eval"
		}
		tool := newTool(
			"id", tid,
			"name", toolName,
			"result", orUndef(truncateResult(output, 6000)),
			"result_images", piImagesVal(imgs),
			"is_error", piErrorVal(failed),
			"done", true,
			"started_at", orUndef(startedAt),
		)
		out = append(out, &Item{ID: itemID, Kind: "notice", Time: tm, Text: `Background task "` + title + `" ` + verb, Tool: tool})
	}
	return out
}

func ircCustomItems(uuid, tm, customType, rawText string, details *jsonx.Object) []*Item {
	from := piCustomStr(details, "fromLabel")
	if from == "" {
		from = piCustomStr(details, "from")
	}
	if from == "" {
		from = piCustomStr(details, "pool")
	}
	from = trim(from)

	var body string
	if customType == "irc:incoming" {
		body = piCustomStr(details, "message")
		if body == "" {
			body = piCustomStr(details, "body")
		}
	} else {
		body = piCustomStr(details, "body")
		if body == "" {
			body = piCustomStr(details, "message")
		}
	}
	body = trim(body)
	if body == "" {
		trimmed := trim(rawText)
		inner := trimmed
		if m := reIRCWrap.FindStringSubmatch(trimmed); m != nil {
			inner = trim(m[1])
		}
		if loc := reIRCFrom.FindStringSubmatchIndex(inner); loc != nil {
			if from == "" {
				from = trim(inner[loc[2]:loc[3]])
			}
			inner = trim(inner[loc[1]:])
		}
		body = unescapeHarnessTags(inner)
	}
	body = trim(stripANSI(body))
	if body == "" {
		return nil
	}
	return []*Item{{ID: uuid, Kind: "teammate", Time: tm, From: from, Text: truncate(body, 8000)}}
}

func launchCompletionItems(uuid, tm string, details *jsonx.Object) []*Item {
	if details == nil {
		return nil
	}
	daemons, ok := details.Val("daemons").([]any)
	if !ok || len(daemons) == 0 {
		return nil
	}
	var out []*Item
	for idx, raw := range daemons {
		d, ok := jsonx.AsObject(raw)
		if !ok {
			continue
		}
		itemID := uuid
		if idx > 0 {
			itemID = uuid + ":" + strconv.Itoa(idx)
		}
		name := piFirstNonEmpty(piCustomStr(d, "key"), piCustomStr(d, "label"), piCustomStr(d, "name"), "process")
		exitCode, hasExit := piCustomInt(d.Val("exitCode"))
		failed := piCustomStr(d, "state") == "failed" || (hasExit && exitCode != 0)
		verb := "completed"
		if failed {
			if hasExit {
				verb = "failed (exit code " + strconv.FormatInt(exitCode, 10) + ")"
			} else {
				verb = "failed"
			}
		} else if hasExit {
			verb = "completed (exit code " + strconv.FormatInt(exitCode, 10) + ")"
		}
		command := trim(piCustomStr(d, "command"))
		var inVal any = undef
		if command != "" {
			inVal = obj("command", truncate(command, 4000))
		}
		tid := piCustomStr(d, "id")
		if tid == "" {
			tid = piCustomStr(d, "key")
		}
		if tid == "" {
			tid = itemID
		}
		tool := newTool(
			"id", tid,
			"name", "Bash",
			"input", inVal,
			"is_error", piErrorVal(failed),
			"done", true,
			"started_at", orUndef(isoFromEpochMs(d.Val("startedAt"))),
		)
		out = append(out, &Item{ID: itemID, Kind: "notice", Time: tm, Text: `Background command "` + name + `" ` + verb, Tool: tool})
	}
	return out
}

func lateDiagnosticItems(uuid, tm, rawText string, details *jsonx.Object) []*Item {
	if details == nil {
		return nil
	}
	files, ok := details.Val("files").([]any)
	if !ok || len(files) == 0 {
		return nil
	}
	var names, summaries, messages []string
	errored := false
	for _, f := range files {
		o, ok := jsonx.AsObject(f)
		if !ok {
			continue
		}
		if p := trim(piCustomStr(o, "path")); p != "" {
			if b := piBaseName(p); b != "" {
				names = append(names, b)
			}
		}
		if sum := trim(piCustomStr(o, "summary")); sum != "" {
			summaries = append(summaries, sum)
		}
		if o.Val("errored") == true {
			errored = true
		}
		if msgs, ok := o.Val("messages").([]any); ok {
			for _, m := range msgs {
				if s, ok := m.(string); ok && trim(s) != "" {
					messages = append(messages, stripANSI(s))
				}
			}
		}
	}
	head := "Late diagnostics"
	if len(names) == 1 {
		head = "Late diagnostics: " + names[0]
	} else if len(names) > 1 {
		head = "Late diagnostics: " + strings.Join(names[:2], ", ")
		if len(names) > 2 {
			head += " +" + strconv.Itoa(len(names)-2)
		}
	}
	if len(summaries) > 0 {
		head += " (" + strings.Join(summaries, ", ") + ")"
	}
	title := piFirstNonEmpty(head, "Late diagnostics")
	resultText := strings.Join(messages, "\n")
	if len(messages) == 0 {
		resultText = trim(stripANSI(unescapeHarnessTags(unwrapSystemNotice(rawText))))
	}
	verb := "finished"
	if errored {
		verb = "failed"
	}
	tool := newTool(
		"id", uuid,
		"name", "Diagnostics",
		"result", orUndef(truncateResult(resultText, 6000)),
		"is_error", piErrorVal(errored),
		"done", true,
	)
	return []*Item{{ID: uuid, Kind: "notice", Time: tm, Text: `Monitor "` + title + `" ` + verb, Tool: tool}}
}

func asyncNotifyItems(uuid, tm string, details *jsonx.Object) []*Item {
	if details == nil {
		return nil
	}
	reports, ok := details.Val("reports").([]any)
	if !ok || len(reports) == 0 {
		return nil
	}
	var out []*Item
	for idx, raw := range reports {
		r, ok := jsonx.AsObject(raw)
		if !ok {
			continue
		}
		itemID := uuid
		if idx > 0 {
			itemID = uuid + ":" + strconv.Itoa(idx)
		}
		rid := trim(piCustomStr(r, "id"))
		if rid == "" {
			rid = "job"
		}
		pat := trim(piCustomStr(r, "pattern"))
		cand := rid
		if pat != "" {
			cand = rid + " /" + pat + "/"
		}
		title := piFirstNonEmpty(cand, "job")
		var matched []string
		if rawLines, ok := r.Val("lines").([]any); ok {
			for _, l := range rawLines {
				if s, ok := l.(string); ok {
					matched = append(matched, stripANSI(s))
				}
			}
		}
		omitted := int64(0)
		if o, ok := piCustomInt(r.Val("omitted")); ok && o > 0 {
			omitted = o
		}
		total := int64(len(matched)) + omitted
		verb := "completed"
		if total > 0 {
			unit := "lines"
			if total == 1 {
				unit = "line"
			}
			verb = "matched " + strconv.FormatInt(total, 10) + " " + unit
		}
		bodyLines := append([]string(nil), matched...)
		if omitted > 0 {
			bodyLines = append(bodyLines, "… "+strconv.FormatInt(omitted, 10)+" more")
		}
		if r.Val("stopped") == true {
			bodyLines = append(bodyLines, "Matched too often: notify is off for it")
		}
		tool := newTool(
			"id", rid,
			"name", "Monitor",
			"result", orUndef(truncateResult(strings.Join(bodyLines, "\n"), 6000)),
			"done", true,
		)
		out = append(out, &Item{ID: itemID, Kind: "notice", Time: tm, Text: `Monitor "` + title + `" ` + verb, Tool: tool})
	}
	return out
}

func tanResultItems(uuid, tm, rawText string, details *jsonx.Object) []*Item {
	if details == nil {
		return nil
	}
	agentID := piCustomStr(details, "agentId")
	jobID := piCustomStr(details, "jobId")
	name := piFirstNonEmpty(agentID, jobID, "tan")
	failed := truthy(details.Val("failed"))
	work := piCustomStr(details, "work")
	if work == "" {
		work = rawText
	}
	work = trim(work)
	report := trim(stripANSI(piCustomStr(details, "report")))
	tid := jobID
	if tid == "" {
		tid = agentID
	}
	if tid == "" {
		tid = uuid
	}
	var inVal any = undef
	if work != "" {
		inVal = obj("prompt", truncate(work, 4000))
	}
	verb := "finished"
	if failed {
		verb = "failed"
	}
	tool := newTool(
		"id", tid,
		"name", "Agent",
		"input", inVal,
		"result", orUndef(truncateResult(report, 6000)),
		"is_error", piErrorVal(failed),
		"done", true,
		"started_at", orUndef(isoFromDuration(tm, details.Val("durationMs"))),
	)
	return []*Item{{ID: uuid, Kind: "notice", Time: tm, Text: `Agent "` + name + `" ` + verb, Tool: tool}}
}

func advisorItems(uuid, tm string, details *jsonx.Object) []*Item {
	if details == nil {
		return nil
	}
	notes, ok := details.Val("notes").([]any)
	if !ok || len(notes) == 0 {
		return nil
	}
	sources := map[string]bool{}
	var sole string
	type rawNote struct {
		advisor  string
		severity string
		note     string
	}
	var rawNotes []rawNote
	for _, item := range notes {
		o, ok := jsonx.AsObject(item)
		if !ok {
			continue
		}
		note := trim(stripANSI(piCustomStr(o, "note")))
		if note == "" {
			continue
		}
		adv := trim(piCustomStr(o, "advisor"))
		source := ""
		if adv != "" && adv != "default" {
			source = adv
		}
		if !sources[source] {
			sources[source] = true
			sole = source
		}
		rawNotes = append(rawNotes, rawNote{
			advisor:  source,
			severity: trim(piCustomStr(o, "severity")),
			note:     note,
		})
	}
	if len(rawNotes) == 0 {
		return nil
	}
	attribute := len(sources) > 1
	if len(sources) != 1 {
		sole = ""
	}
	labels := map[string]string{"blocker": "[Blocker] ", "concern": "[Concern] ", "nit": "[Nit] "}
	formatted := make([]string, len(rawNotes))
	for i, n := range rawNotes {
		prefix := labels[n.severity]
		if attribute && n.advisor != "" {
			prefix += n.advisor + " · "
		}
		formatted[i] = prefix + n.note
	}
	from := sole
	if from == "" {
		from = "Advisor"
	}
	return []*Item{{ID: uuid, Kind: "teammate", Time: tm, From: from, Text: truncate(strings.Join(formatted, "\n\n"), 8000)}}
}

// piCustomItems turns a displayed pi / omp custom_message (or role: "custom")
// into structured chat items matching electron/herdr/pi-custom.ts byte for byte.
func piCustomItems(uuid, tm, customType, rawText string, images []Image, rawDetails any) []*Item {
	details, _ := jsonx.AsObject(rawDetails)
	switch customType {
	case "async-result":
		if items := asyncResultItems(uuid, tm, rawText, images, details); len(items) > 0 {
			return items
		}
	case "irc:incoming", "irc:autoreply", "irc:relay", "irc:workpool":
		if items := ircCustomItems(uuid, tm, customType, rawText, details); len(items) > 0 {
			return items
		}
	case "launch-completion":
		if items := launchCompletionItems(uuid, tm, details); len(items) > 0 {
			return items
		}
	case "lsp-late-diagnostic":
		if items := lateDiagnosticItems(uuid, tm, rawText, details); len(items) > 0 {
			return items
		}
	case "async-notify":
		if items := asyncNotifyItems(uuid, tm, details); len(items) > 0 {
			return items
		}
	case "tan-result":
		if items := tanResultItems(uuid, tm, rawText, details); len(items) > 0 {
			return items
		}
	case "advisor":
		if items := advisorItems(uuid, tm, details); len(items) > 0 {
			return items
		}
	}
	trimmed := trim(rawText)
	text := trimmed
	if m := reSystemNoticeWrap.FindStringSubmatch(trimmed); m != nil {
		text = trim(unescapeHarnessTags(m[1]))
	}
	if text == "" {
		return nil
	}
	return []*Item{{ID: uuid, Kind: "notice", Time: tm, Text: truncate(text, 2000)}}
}
