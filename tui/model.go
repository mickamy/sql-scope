package tui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mickamy/sql-scope/scope/event"
	scopev1 "github.com/mickamy/sql-scope/scope/gen/scope/v1"
)

// Model is the Bubble Tea model for the sql-scope TUI.
type Model struct {
	target        string
	events        []*scopev1.QueryEvent
	cursor        int
	follow        bool
	width         int
	height        int
	err           error
	conn          *grpc.ClientConn
	stream        scopev1.ScopeService_WatchClient
	inspect       bool
	inspectScroll int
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
		target: target,
		follow: true,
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
		if m.follow {
			m.cursor = len(m.events) - 1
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
			if len(m.events) > 0 {
				m.inspect = true
				m.inspectScroll = 0
			}
			return m, nil
		case "j", "down":
			if len(m.events) > 0 && m.cursor < len(m.events)-1 {
				m.cursor++
			}
			if len(m.events) > 0 && m.cursor == len(m.events)-1 {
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
		"  q: quit  j/k: navigate  enter: inspect",
	}, "\n")
}

// Column widths.
const (
	colMarker   = 2
	colOp       = 9
	colDuration = 10
	colTime     = 5
)

func (m Model) renderList(maxRows int) string {
	innerWidth := max(m.width-4, 20)
	colQuery := max(innerWidth-colMarker-colOp-colDuration-colTime-3, 10)

	title := fmt.Sprintf(" sql-scope (%d queries) ", len(m.events))

	border := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		Width(innerWidth)

	dataRows := max(maxRows-1, 1) // -1 for header row

	start := 0
	if len(m.events) > dataRows {
		start = max(m.cursor-dataRows/2, 0)
		if start+dataRows > len(m.events) {
			start = len(m.events) - dataRows
		}
	}
	end := min(start+dataRows, len(m.events))

	header := fmt.Sprintf("  %-*s %-*s %*s %*s",
		colOp, "Op",
		colQuery, "Query",
		colDuration, "Duration",
		colTime, "Time",
	)

	var rows []string
	rows = append(rows, lipgloss.NewStyle().Bold(true).Render(header))
	for i := start; i < end; i++ {
		ev := m.events[i]
		marker := "  "
		if i == m.cursor {
			marker = "▶ "
		}
		op := opString(ev.GetOp())
		q := truncate(ev.GetQuery(), colQuery)
		if q == "" {
			q = "-"
		}
		dur := formatDuration(ev.GetDuration())
		t := formatTime(ev.GetStartTime())

		row := fmt.Sprintf("%s%-*s %-*s %*s %*s",
			marker,
			colOp, op,
			colQuery, q,
			colDuration, dur,
			colTime, t,
		)
		rows = append(rows, row)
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

func (m Model) renderPreview() string {
	innerWidth := max(m.width-4, 20)

	if m.cursor < 0 || m.cursor >= len(m.events) {
		return ""
	}

	ev := m.events[m.cursor]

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

	ev := m.events[m.cursor]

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
	dur := d.AsDuration()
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
