package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/mickamy/sql-scope/clipboard"
	"github.com/mickamy/sql-scope/explain"
	"github.com/mickamy/sql-scope/query"
	"github.com/mickamy/sql-scope/scope/event"
	scopev1 "github.com/mickamy/sql-scope/scope/gen/scope/v1"
)

type viewMode int

const (
	viewList viewMode = iota
	viewInspect
	viewExplain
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
	dsn           string
	events        []*scopev1.QueryEvent
	cursor        int // index into displayRows
	follow        bool
	width         int
	height        int
	err           error
	conn          *grpc.ClientConn
	stream        scopev1.ScopeService_WatchClient
	view          viewMode
	inspectScroll int
	collapsed     map[string]bool // true = tx is collapsed
	displayRows   []displayRow
	txColorMap    map[string]lipgloss.Color // tx ID → color (assigned by appearance order)

	explainClient  *explain.Client
	explainResult  *explain.Result
	explainErr     error
	explainScroll  int
	explainHScroll int
	explainMode    explain.Mode
	explainQuery   string
	explainArgs    []string

	statusMsg string
}

// eventMsg carries a received QueryEvent from the gRPC stream.
type eventMsg struct{ Event *scopev1.QueryEvent }

// errMsg carries an error from the gRPC connection or stream.
type errMsg struct{ Err error }

type explainResultMsg struct {
	client *explain.Client
	result *explain.Result
	err    error
}

// connectedMsg is sent after successfully establishing the gRPC Watch stream.
type connectedMsg struct {
	conn   *grpc.ClientConn
	stream scopev1.ScopeService_WatchClient
}

// New creates a new Model targeting the given scope server address.
func New(target, dsn string) Model {
	return Model{
		target:    target,
		dsn:       dsn,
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
		if m.view != viewList {
			return m, recvEvent(m.stream)
		}
		m.displayRows, m.txColorMap = rebuildDisplayRows(m.events, m.collapsed)
		if m.follow {
			m.cursor = max(len(m.displayRows)-1, 0)
		}
		return m, recvEvent(m.stream)

	case errMsg:
		m.err = msg.Err
		return m, nil

	case explainResultMsg:
		m.explainClient = msg.client
		m.explainResult = msg.result
		m.explainErr = msg.err
		return m, nil

	case editorResultMsg:
		if msg.err != nil {
			m.view = viewExplain
			m.explainResult = nil
			m.explainErr = msg.err
			m.explainScroll = 0
			m.explainHScroll = 0
			m.explainMode = msg.mode
			return m, nil
		}
		if msg.query == "" {
			return m, nil // cancelled
		}
		m.view = viewExplain
		m.explainResult = nil
		m.explainErr = nil
		m.explainScroll = 0
		m.explainHScroll = 0
		m.explainMode = msg.mode
		m.explainQuery = msg.query
		m.explainArgs = msg.args
		return m, runExplain(m.dsn, m.explainClient, msg.mode, msg.query, msg.args)

	case tea.KeyMsg:
		m.statusMsg = ""
		switch m.view {
		case viewInspect:
			return m.updateInspect(msg)
		case viewExplain:
			return m.updateExplain(msg)
		case viewList:
			return m.updateList(msg)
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

	switch m.view {
	case viewInspect:
		return m.renderInspector()
	case viewExplain:
		return m.renderExplain()
	case viewList:
	}

	listHeight := max(m.height-12, 3)

	help := "  q: quit  j/k: navigate  space: toggle tx  enter: inspect  c: copy"
	if m.dsn != "" {
		help += "  x/X: explain/analyze  e/E: edit+explain"
	}

	parts := []string{
		m.renderList(listHeight),
		m.renderPreview(),
	}
	if m.statusMsg != "" {
		parts = append(parts, m.statusMsg)
	}
	parts = append(parts, help)

	return strings.Join(parts, "\n")
}

func rebuildDisplayRows(
	events []*scopev1.QueryEvent, collapsed map[string]bool,
) ([]displayRow, map[string]lipgloss.Color) {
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

// cursorEvent returns the QueryEvent at the cursor, or nil for tx summary rows.
func (m Model) cursorEvent() *scopev1.QueryEvent {
	if m.cursor < 0 || m.cursor >= len(m.displayRows) {
		return nil
	}
	dr := m.displayRows[m.cursor]
	if dr.kind != rowEvent {
		return nil
	}
	return m.events[dr.eventIdx]
}

func (m Model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		if m.explainClient != nil {
			_ = m.explainClient.Close()
		}
		if m.conn != nil {
			_ = m.conn.Close()
		}
		return m, tea.Quit
	case "enter":
		if len(m.displayRows) > 0 {
			m.view = viewInspect
			m.inspectScroll = 0
		}
		return m, nil
	case "x", "X":
		mode := explain.Explain
		if msg.String() == "X" {
			mode = explain.Analyze
		}
		return m.startExplain(mode)
	case "e", "E":
		mode := explain.Explain
		if msg.String() == "E" {
			mode = explain.Analyze
		}
		return m.startEditExplain(mode)
	case "c":
		ev := m.cursorEvent()
		if ev == nil || ev.GetQuery() == "" {
			return m, nil
		}
		if err := clipboard.Copy(context.Background(), query.Bind(ev.GetQuery(), ev.GetArgs())); err != nil {
			m.statusMsg = "Copy failed: " + err.Error()
		} else {
			m.statusMsg = "Copied to clipboard"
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
	return m, nil
}

func (m Model) startEditExplain(mode explain.Mode) (tea.Model, tea.Cmd) {
	ev := m.cursorEvent()
	if ev == nil || ev.GetQuery() == "" {
		return m, nil
	}

	if m.dsn == "" {
		m.view = viewExplain
		m.explainResult = nil
		m.explainErr = errors.New("DATABASE_URL is not set")
		m.explainScroll = 0
		m.explainHScroll = 0
		m.explainMode = mode
		return m, nil
	}

	return m, openEditor(ev.GetQuery(), ev.GetArgs(), mode)
}

func (m Model) startExplain(mode explain.Mode) (tea.Model, tea.Cmd) {
	ev := m.cursorEvent()
	if ev == nil || ev.GetQuery() == "" {
		return m, nil
	}

	if m.dsn == "" {
		m.view = viewExplain
		m.explainResult = nil
		m.explainErr = errors.New("DATABASE_URL is not set")
		m.explainScroll = 0
		m.explainHScroll = 0
		m.explainMode = mode
		return m, nil
	}

	m.view = viewExplain
	m.explainResult = nil
	m.explainErr = nil
	m.explainScroll = 0
	m.explainHScroll = 0
	m.explainMode = mode
	m.explainQuery = ev.GetQuery()
	m.explainArgs = ev.GetArgs()
	return m, runExplain(m.dsn, m.explainClient, mode, ev.GetQuery(), ev.GetArgs())
}
