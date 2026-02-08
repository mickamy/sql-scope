package tui

import (
	"context"
	"fmt"
	"hash/fnv"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/mickamy/sql-scope/scope/clamp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mickamy/sql-scope/scope/event"
	scopev1 "github.com/mickamy/sql-scope/scope/gen/scope/v1"
)

type rowKind int

const (
	rowEvent rowKind = iota
	rowTxSummary
)

type displayRow struct {
	kind     rowKind
	eventIdx int    // rowEvent: index into Model.events
	txID     string // rowTxSummary: transaction ID
	events   []int  // rowTxSummary: indices of all events in this tx (order preserved)
}

// Model is the Bubble Tea model for the sql-scope TUI.
type Model struct {
	target        string
	events        []*scopev1.QueryEvent
	cursor        int // index into displayRows
	follow        bool
	width         int
	height        int
	err           error
	conn          *grpc.ClientConn
	stream        scopev1.ScopeService_WatchClient
	inspect       bool
	inspectScroll int
	collapsed     map[string]bool // true = tx is collapsed
	displayRows   []displayRow
	txColorMap    map[string]lipgloss.Color // tx ID → color (assigned by appearance order)
}

// eventMsg carries a received QueryEvent from the gRPC stream.
type eventMsg struct{ Event *scopev1.QueryEvent }

// errMsg carries an error from the gRPC connection or stream.
type errMsg struct{ Err error }

// connectedMsg is sent after successfully establishing the gRPC Watch stream.
type connectedMsg struct {
	conn   *grpc.ClientConn
	stream scopev1.ScopeService_WatchClient
}

// New creates a new Model targeting the given scope server address.
func New(target string) Model {
	return Model{
		target:    target,
		follow:    true,
		collapsed: make(map[string]bool),
	}
}

// Init starts the gRPC connection.
func (m Model) Init() tea.Cmd {
	return connect(m.target)
}

func connect(target string) tea.Cmd {
	return func() tea.Msg {
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			return errMsg{Err: fmt.Errorf("dial %s: %w", target, err)}
		}
		client := scopev1.NewScopeServiceClient(conn)
		stream, err := client.Watch(context.Background(), &scopev1.WatchRequest{})
		if err != nil {
			_ = conn.Close()
			return errMsg{Err: fmt.Errorf("watch %s: %w", target, err)}
		}
		return connectedMsg{conn: conn, stream: stream}
	}
}

func recvEvent(stream scopev1.ScopeService_WatchClient) tea.Cmd {
	return func() tea.Msg {
		resp, err := stream.Recv()
		if err != nil {
			return errMsg{Err: err}
		}
		return eventMsg{Event: resp.GetEvent()}
	}
}

// Update handles incoming messages.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case connectedMsg:
		m.conn = msg.conn
		m.stream = msg.stream
		return m, recvEvent(msg.stream)

	case eventMsg:
		m.events = append(m.events, msg.Event)
		m.displayRows, m.txColorMap = rebuildDisplayRows(m.events, m.collapsed)
		if m.follow {
			m.cursor = max(len(m.displayRows)-1, 0)
		}
		return m, recvEvent(m.stream)

	case errMsg:
		m.err = msg.Err
		return m, nil

	case tea.KeyMsg:
		if m.inspect {
			return m.updateInspect(msg)
		}
		switch msg.String() {
		case "q", "ctrl+c":
			if m.conn != nil {
				_ = m.conn.Close()
			}
			return m, tea.Quit
		case "enter":
			if len(m.displayRows) > 0 {
				m.inspect = true
				m.inspectScroll = 0
			}
			return m, nil
		case " ":
			if txID := m.cursorTxID(); txID != "" {
				m.collapsed[txID] = !m.collapsed[txID]
				m.displayRows, m.txColorMap = rebuildDisplayRows(m.events, m.collapsed)
				for i, r := range m.displayRows {
					if r.kind == rowTxSummary && r.txID == txID {
						m.cursor = i
						break
					}
				}
			}
			return m, nil
		case "j", "down":
			if len(m.displayRows) > 0 && m.cursor < len(m.displayRows)-1 {
				m.cursor++
			}
			if len(m.displayRows) > 0 && m.cursor == len(m.displayRows)-1 {
				m.follow = true
			}
			return m, nil
		case "k", "up":
			if m.cursor > 0 {
				m.cursor--
				m.follow = false
			}
			return m, nil
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	}
	return m, nil
}

// View renders the TUI.
func (m Model) View() string {
	if m.width == 0 {
		return ""
	}

	if m.err != nil {
		return friendlyError(m.err, m.width)
	}

	if len(m.events) == 0 {
		return "Waiting for queries..."
	}

	if m.inspect {
		return m.renderInspector()
	}

	listHeight := max(m.height-12, 3)

	return strings.Join([]string{
		m.renderList(listHeight),
		m.renderPreview(),
		"  q: quit  j/k: navigate  space: toggle tx  enter: inspect",
	}, "\n")
}

func rebuildDisplayRows(events []*scopev1.QueryEvent, collapsed map[string]bool) ([]displayRow, map[string]lipgloss.Color) {
	var rows []displayRow
	seenTx := make(map[string]bool)
	colorMap := make(map[string]lipgloss.Color)
	txCount := 0

	for i := range events {
		ev := events[i]
		txID := ev.GetTxId()

		switch {
		case txID != "" && event.Op(ev.GetOp()) == event.OpBegin && !seenTx[txID]:
			seenTx[txID] = true
			colorMap[txID] = txColors[txCount%len(txColors)]
			txCount++
			// Collect all events with this txID.
			var indices []int
			for j := range events {
				if events[j].GetTxId() == txID {
					indices = append(indices, j)
				}
			}
			rows = append(rows, displayRow{
				kind:   rowTxSummary,
				txID:   txID,
				events: indices,
			})
			if !collapsed[txID] {
				for _, j := range indices {
					rows = append(rows, displayRow{
						kind:     rowEvent,
						eventIdx: j,
					})
				}
			}
		case txID != "" && seenTx[txID]:
			// Already handled by summary — skip.
		default:
			// Non-tx event.
			rows = append(rows, displayRow{
				kind:     rowEvent,
				eventIdx: i,
			})
		}
	}

	return rows, colorMap
}

// Column widths.
const (
	colMarker   = 4 // "▶ " or "▾ " (2) + indent/space (2)
	colOp       = 9
	colDuration = 10
	colTime     = 5
)

// txColors is a palette for coloring transaction rows.
var txColors = []lipgloss.Color{"6", "3", "5", "2", "4", "1"}

// txColor returns a deterministic color for the given transaction ID.
func txColor(txID string) lipgloss.Color {
	h := fnv.New32a()
	_, _ = h.Write([]byte(txID))
	return txColors[h.Sum32()%clamp.Uint32(len(txColors))]
}

// txQueryCount returns the number of non-lifecycle (Begin/Commit/Rollback) events in a tx.
func (m Model) txQueryCount(indices []int) int {
	n := 0
	for _, idx := range indices {
		switch event.Op(m.events[idx].GetOp()) {
		case event.OpBegin, event.OpCommit, event.OpRollback:
		case event.OpQuery, event.OpExec, event.OpPrepare:
			n++
		}
	}
	return n
}

// txWallDuration returns the wall-clock duration from the first event's StartTime
// to the last event's StartTime + Duration.
func (m Model) txWallDuration(indices []int) time.Duration {
	if len(indices) == 0 {
		return 0
	}
	first := m.events[indices[0]]
	last := m.events[indices[len(indices)-1]]

	start := first.GetStartTime().AsTime()
	end := last.GetStartTime().AsTime().Add(last.GetDuration().AsDuration())
	return end.Sub(start)
}

// cursorTxID returns the tx ID for the current cursor row, or "" if not tx-related.
func (m Model) cursorTxID() string {
	if m.cursor < 0 || m.cursor >= len(m.displayRows) {
		return ""
	}
	dr := m.displayRows[m.cursor]
	switch dr.kind {
	case rowTxSummary:
		return dr.txID
	case rowEvent:
		return m.events[dr.eventIdx].GetTxId()
	}
	return ""
}

// isTxChild returns true if the display row at index i is an event that belongs
// to a tx summary (i.e. the preceding summary row exists).
func (m Model) isTxChild(drIdx int) bool {
	if drIdx < 0 || drIdx >= len(m.displayRows) {
		return false
	}
	dr := m.displayRows[drIdx]
	if dr.kind != rowEvent {
		return false
	}
	ev := m.events[dr.eventIdx]
	return ev.GetTxId() != ""
}

func (m Model) renderList(maxRows int) string {
	innerWidth := max(m.width-4, 20)
	colQuery := max(innerWidth-colMarker-colOp-colDuration-colTime-3, 10)

	title := fmt.Sprintf(" sql-scope (%d queries) ", len(m.events))

	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Width(innerWidth)

	dataRows := max(maxRows-1, 1) // -1 for header row

	start := 0
	if len(m.displayRows) > dataRows {
		start = max(m.cursor-dataRows/2, 0)
		if start+dataRows > len(m.displayRows) {
			start = len(m.displayRows) - dataRows
		}
	}
	end := min(start+dataRows, len(m.displayRows))

	header := fmt.Sprintf("    %-*s %-*s %*s %*s",
		colOp, "Op",
		colQuery, "Query",
		colDuration, "Duration",
		colTime, "Time",
	)

	var rows []string
	rows = append(rows, lipgloss.NewStyle().Bold(true).Render(header))
	for i := start; i < end; i++ {
		dr := m.displayRows[i]
		isCursor := i == m.cursor

		switch dr.kind {
		case rowTxSummary:
			rows = append(rows, m.renderTxSummaryRow(dr, isCursor, colQuery))
		case rowEvent:
			rows = append(rows, m.renderEventRow(dr, i, isCursor, colQuery))
		}
	}

	borderColor := lipgloss.Color("240")
	border = border.BorderForeground(borderColor)
	content := strings.Join(rows, "\n")

	box := border.Render(content)
	lines := strings.Split(box, "\n")
	if len(lines) > 0 {
		borderFg := lipgloss.NewStyle().Foreground(borderColor)
		titleStyle := lipgloss.NewStyle().Bold(true)
		dashes := max(innerWidth-len([]rune(title)), 0)
		lines[0] = borderFg.Render("╭") +
			titleStyle.Render(title) +
			borderFg.Render(strings.Repeat("─", dashes)+"╮")
		box = strings.Join(lines, "\n")
	}

	return box
}

func (m Model) renderTxSummaryRow(dr displayRow, isCursor bool, colQuery int) string {
	marker := "  "
	if isCursor {
		marker = "▶ "
	}

	chevron := "▾ "
	if m.collapsed[dr.txID] {
		chevron = "▸ "
	}

	nq := m.txQueryCount(dr.events)
	label := fmt.Sprintf("%d queries", nq)
	if nq == 1 {
		label = "1 query"
	}

	dur := formatDurationValue(m.txWallDuration(dr.events))
	t := formatTime(m.events[dr.events[0]].GetStartTime())

	styled := lipgloss.NewStyle().Foreground(m.txColorMap[dr.txID])

	return fmt.Sprintf("%s%s%s %-*s %*s %*s",
		marker,
		styled.Render(chevron),
		padRight(styled.Render("Tx"), colOp),
		colQuery, label,
		colDuration, dur,
		colTime, t,
	)
}

func (m Model) renderEventRow(dr displayRow, drIdx int, isCursor bool, colQuery int) string {
	ev := m.events[dr.eventIdx]
	marker := "  "
	if isCursor {
		marker = "▶ "
	}

	op := opString(ev.GetOp())
	dur := formatDuration(ev.GetDuration())
	t := formatTime(ev.GetStartTime())

	indent := "  " // non-tx: align with chevron space
	cq := colQuery
	if m.isTxChild(drIdx) {
		indent = "    " // tx child: extra indent
		cq = max(colQuery-2, 1)
	}

	q := truncate(ev.GetQuery(), cq)
	if q == "" {
		q = "-"
	}

	if m.isTxChild(drIdx) {
		styled := lipgloss.NewStyle().Foreground(m.txColorMap[ev.GetTxId()])
		return fmt.Sprintf("%s%s%s %-*s %*s %*s",
			marker,
			indent,
			padRight(styled.Render(op), colOp),
			cq, q,
			colDuration, dur,
			colTime, t,
		)
	}

	return fmt.Sprintf("%s%s%-*s %-*s %*s %*s",
		marker,
		indent,
		colOp, op,
		cq, q,
		colDuration, dur,
		colTime, t,
	)
}

func (m Model) renderPreview() string {
	innerWidth := max(m.width-4, 20)

	if m.cursor < 0 || m.cursor >= len(m.displayRows) {
		return ""
	}

	dr := m.displayRows[m.cursor]

	switch dr.kind {
	case rowTxSummary:
		return m.renderTxPreview(dr, innerWidth)
	case rowEvent:
		return m.renderEventPreview(dr, innerWidth)
	}

	return ""
}

func (m Model) renderTxPreview(dr displayRow, innerWidth int) string {
	nq := m.txQueryCount(dr.events)
	dur := m.txWallDuration(dr.events)

	var lines []string
	lines = append(lines, "Type:     Transaction")

	label := fmt.Sprintf("%d queries", nq)
	if nq == 1 {
		label = "1 query"
	}
	lines = append(lines, "Queries:  "+label)
	lines = append(lines, "Duration: "+formatDurationValue(dur))
	lines = append(lines, "Tx:       "+dr.txID)

	maxQueryLen := max(innerWidth-14, 20) // 14 = len("  Query   ") + padding
	for _, idx := range dr.events {
		ev := m.events[idx]
		op := event.Op(ev.GetOp())
		switch op {
		case event.OpBegin, event.OpCommit, event.OpRollback:
		case event.OpQuery, event.OpExec, event.OpPrepare:
			q := truncate(ev.GetQuery(), maxQueryLen)
			lines = append(lines, fmt.Sprintf("  %-8s %s", op.String(), q))
		}
	}

	content := strings.Join(lines, "\n")

	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Width(innerWidth).
		BorderForeground(lipgloss.Color("240"))

	return border.Render(content)
}

func (m Model) renderEventPreview(dr displayRow, innerWidth int) string {
	ev := m.events[dr.eventIdx]

	var lines []string
	lines = append(lines, "Op:       "+opString(ev.GetOp()))

	if q := ev.GetQuery(); q != "" {
		maxQueryLen := max(innerWidth-10, 20) // 10 = len("Query:    ")
		lines = append(lines, "Query:    "+truncate(q, maxQueryLen))
	}

	if len(ev.GetArgs()) > 0 {
		lines = append(lines, fmt.Sprintf("Args:     [%s]", strings.Join(ev.GetArgs(), ", ")))
	}

	lines = append(lines, "Duration: "+formatDuration(ev.GetDuration()))

	if ev.GetError() != "" {
		lines = append(lines, "Error:    "+ev.GetError())
	}

	if callers := ev.GetCallers(); len(callers) > 0 {
		lines = append(lines, "Callers:")
		for _, c := range callers {
			lines = append(lines, fmt.Sprintf("  %s:%d  %s", shortFile(c.GetFile()), c.GetLine(), shortFunc(c.GetFunction())))
		}
	}

	if ev.GetTxId() != "" {
		lines = append(lines, "Tx:       "+ev.GetTxId())
	}

	content := strings.Join(lines, "\n")

	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Width(innerWidth).
		BorderForeground(lipgloss.Color("240"))

	return border.Render(content)
}

func (m Model) updateInspect(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		if m.conn != nil {
			_ = m.conn.Close()
		}
		return m, tea.Quit
	case "q", "esc":
		m.inspect = false
		return m, nil
	case "j", "down":
		m.inspectScroll++
		return m, nil
	case "k", "up":
		if m.inspectScroll > 0 {
			m.inspectScroll--
		}
		return m, nil
	}
	return m, nil
}

func (m Model) renderInspector() string {
	innerWidth := max(m.width-4, 20)
	// -4 for top/bottom border and help line padding
	visibleRows := max(m.height-4, 3)

	if m.cursor < 0 || m.cursor >= len(m.displayRows) {
		return ""
	}

	dr := m.displayRows[m.cursor]

	var lines []string
	switch dr.kind {
	case rowTxSummary:
		lines = m.inspectorTxLines(dr, innerWidth)
	case rowEvent:
		lines = m.inspectorEventLines(dr)
	}

	// clamp scroll
	maxScroll := max(len(lines)-visibleRows, 0)
	if m.inspectScroll > maxScroll {
		m.inspectScroll = maxScroll
	}

	end := min(m.inspectScroll+visibleRows, len(lines))
	visible := lines[m.inspectScroll:end]
	content := strings.Join(visible, "\n")

	borderColor := lipgloss.Color("240")
	box := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Width(innerWidth).
		BorderForeground(borderColor).
		Render(content)

	// Replace top border with title
	boxLines := strings.Split(box, "\n")
	if len(boxLines) > 0 {
		borderFg := lipgloss.NewStyle().Foreground(borderColor)
		titleStyle := lipgloss.NewStyle().Bold(true)
		title := " Inspector "
		dashes := max(innerWidth-len([]rune(title)), 0)
		boxLines[0] = borderFg.Render("╭") +
			titleStyle.Render(title) +
			borderFg.Render(strings.Repeat("─", dashes)+"╮")
	}

	// Replace bottom border with help
	if n := len(boxLines); n > 0 {
		borderFg := lipgloss.NewStyle().Foreground(borderColor)
		help := " esc: back  j/k: scroll "
		dashes := max(innerWidth-len([]rune(help)), 0)
		boxLines[n-1] = borderFg.Render("╰"+strings.Repeat("─", dashes)) +
			lipgloss.NewStyle().Faint(true).Render(help) +
			borderFg.Render("╯")
	}

	return strings.Join(boxLines, "\n")
}

func (m Model) inspectorTxLines(dr displayRow, innerWidth int) []string {
	nq := m.txQueryCount(dr.events)
	dur := m.txWallDuration(dr.events)

	lines := make([]string, 0, 7+len(dr.events))
	lines = append(lines, "Type:     Transaction")

	label := fmt.Sprintf("%d queries", nq)
	if nq == 1 {
		label = "1 query"
	}
	lines = append(lines, "Queries:  "+label)
	lines = append(lines, "Duration: "+formatDurationValue(dur))
	lines = append(lines, "Time:     "+formatTimeFull(m.events[dr.events[0]].GetStartTime()))
	lines = append(lines, "Tx:       "+dr.txID)

	lines = append(lines, "")
	lines = append(lines, "Events:")
	for _, idx := range dr.events {
		ev := m.events[idx]
		op := opString(ev.GetOp())
		q := truncate(ev.GetQuery(), max(innerWidth-24, 20))
		if q == "" {
			q = "-"
		}
		dur := formatDuration(ev.GetDuration())
		lines = append(lines, fmt.Sprintf("  %-8s %-*s %s", op, max(innerWidth-34, 10), q, dur))
	}

	return lines
}

func (m Model) inspectorEventLines(dr displayRow) []string {
	ev := m.events[dr.eventIdx]

	var lines []string
	lines = append(lines, "Op:       "+opString(ev.GetOp()))

	if q := ev.GetQuery(); q != "" {
		lines = append(lines, "Query:")
		for l := range strings.SplitSeq(q, "\n") {
			lines = append(lines, "  "+strings.TrimSpace(l))
		}
	}

	if len(ev.GetArgs()) > 0 {
		lines = append(lines,
			fmt.Sprintf("Args:     [%s]", strings.Join(ev.GetArgs(), ", ")))
	}

	lines = append(lines, "Duration: "+formatDuration(ev.GetDuration()))
	lines = append(lines, "Time:     "+formatTimeFull(ev.GetStartTime()))

	if ev.GetRowsAffected() > 0 {
		lines = append(lines, fmt.Sprintf("Rows:     %d", ev.GetRowsAffected()))
	}

	if ev.GetError() != "" {
		lines = append(lines, "Error:    "+ev.GetError())
	}

	if callers := ev.GetCallers(); len(callers) > 0 {
		lines = append(lines, "Callers:")
		for _, c := range callers {
			lines = append(lines, fmt.Sprintf(
				"  %s:%d  %s",
				shortFile(c.GetFile()), c.GetLine(), shortFunc(c.GetFunction()),
			))
		}
	}

	if ev.GetTxId() != "" {
		lines = append(lines, "Tx:       "+ev.GetTxId())
	}

	return lines
}

func formatTimeFull(t *timestamppb.Timestamp) string {
	if t == nil {
		return "-"
	}
	return t.AsTime().In(time.Local).Format("15:04:05") //nolint:gosmopolitan // TUI displays local time
}

func opString(op int32) string {
	return event.Op(op).String()
}

func shortFile(path string) string {
	if i := strings.LastIndex(path, "/"); i >= 0 {
		return path[i+1:]
	}
	return path
}

func shortFunc(name string) string {
	// "github.com/foo/bar.Handler" → "Handler"
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	// "bar.Handler" → "Handler"
	if i := strings.Index(name, "."); i >= 0 {
		name = name[i+1:]
	}
	return name
}

func padRight(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}

var reSpaces = regexp.MustCompile(`\s+`)

func truncate(s string, maxLen int) string {
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 1 {
		return s[:maxLen]
	}
	return s[:maxLen-1] + "…"
}

func formatDuration(d *durationpb.Duration) string {
	if d == nil {
		return "-"
	}
	return formatDurationValue(d.AsDuration())
}

func formatDurationValue(dur time.Duration) string {
	switch {
	case dur < time.Millisecond:
		us := float64(dur.Microseconds())
		return fmt.Sprintf("%.0fµs", us)
	case dur < time.Second:
		ms := float64(dur.Microseconds()) / 1000
		return fmt.Sprintf("%.1fms", ms)
	}
	return fmt.Sprintf("%.2fs", dur.Seconds())
}

func formatTime(t *timestamppb.Timestamp) string {
	if t == nil {
		return "-"
	}
	return t.AsTime().In(time.Local).Format("15:04") //nolint:gosmopolitan // TUI displays local time
}

func friendlyError(err error, width int) string {
	msg := err.Error()

	var text string
	switch {
	case strings.Contains(msg, "connection refused"),
		strings.Contains(msg, "Unavailable"):
		text = "Could not connect to scope server.\n" +
			"Is the application running with sql-scope enabled?\n\n" +
			"Error: " + msg
	}
	if text == "" {
		text = "Error: " + msg
	}

	return lipgloss.NewStyle().Width(width).Render(text)
}
