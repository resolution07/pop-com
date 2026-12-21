package server

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"go.bug.st/serial"

	"pop-com/internal/opcom"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
}

//go:embed index.html
var indexHTML []byte

type FrameView struct {
	N            int    `json:"n"`
	RawHex       string `json:"raw_hex"`
	PayloadHex   string `json:"payload_hex"`
	PayloadASCII string `json:"payload_ascii"`
	Checksum     string `json:"checksum"`
	HeaderOK     bool   `json:"header_ok"`
	ChecksumOK   bool   `json:"checksum_ok"`
}

type Transaction struct {
	ID         int64       `json:"id"`
	Time       time.Time   `json:"time"`
	TimeMS     int64       `json:"time_ms"`
	Source     string      `json:"source"`
	Label      string      `json:"label,omitempty"`
	Mode       string      `json:"mode"`
	TXHex      string      `json:"tx_hex"`
	TXFrames   []FrameView `json:"tx_frames"`
	RXHex      string      `json:"rx_hex"`
	RXFrames   []FrameView `json:"rx_frames"`
	RXRestHex  string      `json:"rx_rest_hex,omitempty"`
	RXFirstMS  int64       `json:"rx_first_ms"`
	DurationMS int64       `json:"duration_ms"`
	Error      string      `json:"error,omitempty"`
}

type ModemBits struct {
	CTS bool `json:"cts"`
	DSR bool `json:"dsr"`
	RI  bool `json:"ri"`
	DCD bool `json:"dcd"`
}

type Status struct {
	Port             string     `json:"port"`
	Baud             int        `json:"baud"`
	Open             bool       `json:"open"`
	DTR              bool       `json:"dtr"`
	RTS              bool       `json:"rts"`
	Modem            *ModemBits `json:"modem,omitempty"`
	LastError        string     `json:"last_error,omitempty"`
	TransactionCount int        `json:"transactions"`
	LastID           int64      `json:"last_id"`
	ServerTime       time.Time  `json:"server_time"`
}

type SendRequest struct {
	PayloadHex string `json:"payload_hex"`
	RawHex     string `json:"raw_hex"`
	Source     string `json:"source"`
	Label      string `json:"label"`
	TimeoutMS  int    `json:"timeout_ms"`
	QuietMS    int    `json:"quiet_ms"`
	Mode       string `json:"mode"`
}

type LinesRequest struct {
	DTR *bool `json:"dtr"`
	RTS *bool `json:"rts"`
}

type Service struct {
	mu       sync.Mutex
	path     string
	baud     int
	port     serial.Port
	dtr      bool
	rts      bool
	lastErr  string
	readWait time.Duration

	nextID int64
	txns   []Transaction
	maxTx  int
}

func NewService(path string, baud int) *Service {
	if baud <= 0 {
		baud = opcom.DefaultBaudRate
	}
	return &Service{
		path:     path,
		baud:     baud,
		readWait: 20 * time.Millisecond,
		maxTx:    1000,
	}
}

func (s *Service) Open() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openLocked()
}

func (s *Service) openLocked() error {
	if s.port != nil {
		return nil
	}
	port, err := serial.Open(s.path, &serial.Mode{
		BaudRate: s.baud,
		DataBits: 8,
		Parity:   serial.NoParity,
		StopBits: serial.OneStopBit,
	})
	if err != nil {
		s.lastErr = err.Error()
		return err
	}
	_ = port.SetReadTimeout(s.readWait)
	// Инициализация линий как в opencom/sniffed data.
	if err := port.SetRTS(true); err != nil {
		_ = port.Close()
		s.lastErr = err.Error()
		return err
	}
	if err := port.SetDTR(true); err != nil {
		_ = port.Close()
		s.lastErr = err.Error()
		return err
	}
	time.Sleep(100 * time.Millisecond)
	_ = port.SetRTS(true)
	_ = port.SetDTR(true)
	time.Sleep(200 * time.Millisecond)
	_ = port.ResetInputBuffer()

	s.port = port
	s.dtr = true
	s.rts = true
	s.lastErr = ""
	return nil
}

func (s *Service) closeLocked() {
	if s.port != nil {
		_ = s.port.Close()
		s.port = nil
	}
}

func (s *Service) Reopen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeLocked()
	return s.openLocked()
}

func (s *Service) SetLines(req LinesRequest) (Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.port == nil {
		if err := s.openLocked(); err != nil {
			return s.statusLocked(), err
		}
	}
	if req.DTR != nil {
		if err := s.port.SetDTR(*req.DTR); err != nil {
			s.lastErr = err.Error()
			return s.statusLocked(), err
		}
		s.dtr = *req.DTR
	}
	if req.RTS != nil {
		if err := s.port.SetRTS(*req.RTS); err != nil {
			s.lastErr = err.Error()
			return s.statusLocked(), err
		}
		s.rts = *req.RTS
	}
	return s.statusLocked(), nil
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

func (s *Service) statusLocked() Status {
	st := Status{
		Port:             s.path,
		Baud:             s.baud,
		Open:             s.port != nil,
		DTR:              s.dtr,
		RTS:              s.rts,
		LastError:        s.lastErr,
		TransactionCount: len(s.txns),
		LastID:           s.nextID,
		ServerTime:       time.Now().UTC(),
	}
	if s.port != nil {
		if m, err := s.port.GetModemStatusBits(); err == nil {
			st.Modem = &ModemBits{CTS: m.CTS, DSR: m.DSR, RI: m.RI, DCD: m.DCD}
		}
	}
	return st
}

func (s *Service) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.txns = nil
}

func (s *Service) Transactions(after int64, limit int) ([]Transaction, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	out := make([]Transaction, 0)
	for _, t := range s.txns {
		if t.ID > after {
			out = append(out, t)
		}
	}
	if len(out) > limit {
		if after == 0 {
			out = out[len(out)-limit:]
		} else {
			out = out[:limit]
		}
	}
	var lastStored int64
	if len(s.txns) > 0 {
		lastStored = s.txns[len(s.txns)-1].ID
	}
	return out, lastStored
}

// Snapshot возвращает последние limit транзакций, ID последней сохранённой и статус.
func (s *Service) Snapshot(limit int) ([]Transaction, int64, Status) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 {
		limit = 200
	}
	if limit > 1000 {
		limit = 1000
	}
	start := 0
	if len(s.txns) > limit {
		start = len(s.txns) - limit
	}
	out := make([]Transaction, 0, len(s.txns)-start)
	out = append(out, s.txns[start:]...)
	var lastStored int64
	if len(s.txns) > 0 {
		lastStored = s.txns[len(s.txns)-1].ID
	}
	return out, lastStored, s.statusLocked()
}

func (s *Service) Exchange(req SendRequest) (Transaction, error) {
	hasPayload := strings.TrimSpace(req.PayloadHex) != ""
	hasRaw := strings.TrimSpace(req.RawHex) != ""
	if hasPayload == hasRaw {
		return Transaction{}, errors.New("укажите ровно одно поле: payload_hex или raw_hex")
	}

	var tx []byte
	var err error
	if hasPayload {
		payload, e := opcom.ParseHex(req.PayloadHex)
		if e != nil {
			return Transaction{}, fmt.Errorf("payload_hex: %w", e)
		}
		tx, err = opcom.Encode(payload)
		if err != nil {
			return Transaction{}, err
		}
	} else {
		tx, err = opcom.ParseHex(req.RawHex)
		if err != nil {
			return Transaction{}, fmt.Errorf("raw_hex: %w", err)
		}
		if len(tx) == 0 {
			return Transaction{}, errors.New("raw_hex пуст")
		}
		if len(tx) > 512 {
			return Transaction{}, errors.New("raw_hex слишком длинный (максимум 512 байт)")
		}
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "bytewise"
	}
	if mode != "bytewise" && mode != "whole" {
		return Transaction{}, errors.New("mode должен быть bytewise или whole")
	}
	timeout := req.TimeoutMS
	if timeout <= 0 {
		timeout = 400
	}
	if timeout < 10 {
		timeout = 10
	}
	if timeout > 10000 {
		timeout = 10000
	}
	quiet := req.QuietMS
	if quiet <= 0 {
		quiet = 30
	}
	if quiet < 5 {
		quiet = 5
	}
	if quiet > 2000 {
		quiet = 2000
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = "api"
	}
	label := strings.TrimSpace(req.Label)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextID++
	start := time.Now()
	txViews, _ := framesToViews(tx)
	txn := Transaction{
		ID:        s.nextID,
		Time:      start.UTC(),
		TimeMS:    start.UnixMilli(),
		Source:    source,
		Label:     label,
		Mode:      mode,
		TXHex:     formatHex(tx),
		TXFrames:  txViews,
		RXFrames:  make([]FrameView, 0),
		RXFirstMS: -1,
	}

	store := func() {
		s.txns = append(s.txns, txn)
		if len(s.txns) > s.maxTx {
			s.txns = s.txns[len(s.txns)-s.maxTx:]
		}
	}

	if err := s.openLocked(); err != nil {
		txn.Error = err.Error()
		store()
		return txn, fmt.Errorf("открыть порт: %w", err)
	}
	port := s.port
	_ = port.ResetInputBuffer()

	var ioErr error
	if mode == "bytewise" {
		for _, b := range tx {
			if _, err := port.Write([]byte{b}); err != nil {
				ioErr = err
				break
			}
			if err := port.Drain(); err != nil {
				ioErr = err
				break
			}
		}
	} else {
		_, ioErr = port.Write(tx)
	}

	var rx []byte
	var firstAt time.Duration = -1
	if ioErr == nil {
		deadline := time.Now().Add(time.Duration(timeout) * time.Millisecond)
		var quietDeadline time.Time
		buf := make([]byte, 512)
		for time.Now().Before(deadline) {
			if len(rx) > 0 && time.Now().After(quietDeadline) {
				break
			}
			n, err := port.Read(buf)
			if err != nil {
				ioErr = fmt.Errorf("read: %w", err)
				break
			}
			if n > 0 {
				if firstAt < 0 {
					firstAt = time.Since(start)
				}
				rx = append(rx, buf[:n]...)
				quietDeadline = time.Now().Add(time.Duration(quiet) * time.Millisecond)
			}
		}
	}

	txn.DurationMS = time.Since(start).Milliseconds()
	txn.RXHex = formatHex(rx)
	rxViews, rxRest := framesToViews(rx)
	txn.RXFrames = rxViews
	txn.RXRestHex = rxRest
	if firstAt >= 0 {
		txn.RXFirstMS = firstAt.Milliseconds()
	}
	if ioErr != nil {
		txn.Error = ioErr.Error()
		s.lastErr = ioErr.Error()
		s.closeLocked()
	}
	store()
	return txn, nil
}

func formatHex(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	const digits = "0123456789ABCDEF"
	var sb strings.Builder
	for i, x := range b {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteByte(digits[x>>4])
		sb.WriteByte(digits[x&0x0f])
	}
	return sb.String()
}

func asciiView(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		if c >= 0x20 && c <= 0x7e {
			sb.WriteByte(c)
		} else {
			sb.WriteByte('.')
		}
	}
	return sb.String()
}

func toFrameView(f opcom.Frame) FrameView {
	return FrameView{
		N:            f.N,
		RawHex:       formatHex(f.Raw),
		PayloadHex:   formatHex(f.Payload),
		PayloadASCII: asciiView(f.Payload),
		Checksum:     fmt.Sprintf("%02X", f.Checksum),
		HeaderOK:     f.HeaderOK,
		ChecksumOK:   f.ChecksumOK,
	}
}

func framesToViews(raw []byte) ([]FrameView, string) {
	frames, rest := opcom.ParseFrames(raw)
	views := make([]FrameView, 0, len(frames))
	for _, f := range frames {
		views = append(views, toFrameView(f))
	}
	return views, formatHex(rest)
}

type wsClient struct {
	conn *websocket.Conn
	send chan []byte
}

type hub struct {
	mu      sync.Mutex
	clients map[*wsClient]struct{}
}

type wsMessage struct {
	Type         string        `json:"type"`
	Transactions []Transaction `json:"transactions,omitempty"`
	Transaction  *Transaction  `json:"transaction,omitempty"`
	LastID       int64         `json:"last_id,omitempty"`
	Status       *Status       `json:"status,omitempty"`
}

// Server предоставляет HTTP API, WebSocket и веб-интерфейс.
type Server struct {
	svc *Service
	mux *http.ServeMux
	hub *hub
}

func New(svc *Service) *Server {
	s := &Server{
		svc: svc,
		mux: http.NewServeMux(),
		hub: &hub{clients: make(map[*wsClient]struct{})},
	}
	s.mux.HandleFunc("GET /{$}", s.handleIndex)
	s.mux.HandleFunc("GET /api/ws", s.handleWS)
	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("GET /api/transactions", s.handleTransactions)
	s.mux.HandleFunc("POST /api/send", s.handleSend)
	s.mux.HandleFunc("POST /api/reopen", s.handleReopen)
	s.mux.HandleFunc("POST /api/lines", s.handleLines)
	s.mux.HandleFunc("POST /api/clear", s.handleClear)
	return s
}

func (s *Server) broadcast(msg wsMessage) {
	data, err := json.Marshal(msg)
	if err != nil {
		return
	}
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	for c := range s.hub.clients {
		select {
		case c.send <- data:
		default:
			// Медленный клиент: отключаем, при переподключении он получит snapshot.
			delete(s.hub.clients, c)
			close(c.send)
		}
	}
}

func (s *Server) broadcastTransaction(txn Transaction) {
	st := s.svc.Status()
	s.broadcast(wsMessage{Type: "transaction", Transaction: &txn, Status: &st})
}

func (s *Server) broadcastStatus(st Status) {
	s.broadcast(wsMessage{Type: "status", Status: &st})
}

func (s *Server) writeLoop(c *wsClient) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case msg, ok := <-c.send:
			if !ok {
				_ = c.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
				_ = c.conn.Close()
				return
			}
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				_ = c.conn.Close()
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				_ = c.conn.Close()
				return
			}
		}
	}
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(4096)
	_ = conn.SetReadDeadline(time.Now().Add(70 * time.Second))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(70 * time.Second))
	})

	client := &wsClient{conn: conn, send: make(chan []byte, 256)}

	// Снимок истории и регистрация под hub.mu: broadcast тоже берёт hub.mu,
	// поэтому новые события не потеряются между snapshot и подпиской.
	s.hub.mu.Lock()
	txns, lastID, st := s.svc.Snapshot(200)
	snap := wsMessage{Type: "snapshot", Transactions: txns, LastID: lastID, Status: &st}
	if data, err := json.Marshal(snap); err == nil {
		client.send <- data
	}
	s.hub.clients[client] = struct{}{}
	s.hub.mu.Unlock()

	go s.writeLoop(client)
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	s.hub.mu.Lock()
	if _, ok := s.hub.clients[client]; ok {
		delete(s.hub.clients, client)
		close(client.send)
	}
	s.hub.mu.Unlock()
	_ = conn.Close()
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("некорректный JSON: %w", err)
	}
	return nil
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(indexHTML)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.svc.Status())
}

func (s *Server) handleTransactions(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	limit := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 {
		limit = v
	}
	txns, lastID := s.svc.Transactions(after, limit)
	writeJSON(w, http.StatusOK, map[string]any{
		"transactions": txns,
		"last_id":      lastID,
		"status":       s.svc.Status(),
	})
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	var req SendRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	txn, err := s.svc.Exchange(req)
	if err != nil {
		code := http.StatusBadRequest
		resp := map[string]any{"error": err.Error()}
		if txn.ID != 0 {
			code = http.StatusServiceUnavailable
			resp["transaction"] = txn
			s.broadcastTransaction(txn)
		}
		writeJSON(w, code, resp)
		return
	}
	s.broadcastTransaction(txn)
	writeJSON(w, http.StatusOK, txn)
}

func (s *Server) handleReopen(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Reopen(); err != nil {
		st := s.svc.Status()
		s.broadcastStatus(st)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":  err.Error(),
			"status": st,
		})
		return
	}
	st := s.svc.Status()
	s.broadcastStatus(st)
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleLines(w http.ResponseWriter, r *http.Request) {
	var req LinesRequest
	if err := decodeJSON(r, &req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if req.DTR == nil && req.RTS == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "укажите dtr и/или rts"})
		return
	}
	st, err := s.svc.SetLines(req)
	s.broadcastStatus(st)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":  err.Error(),
			"status": st,
		})
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleClear(w http.ResponseWriter, r *http.Request) {
	s.svc.Clear()
	st := s.svc.Status()
	s.broadcast(wsMessage{Type: "cleared", Status: &st})
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
