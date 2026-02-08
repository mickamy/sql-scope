package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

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
		if m.inspect {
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
