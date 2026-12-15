package tunnel

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// JoinTokenResponse contains the one-time onboarding token and copy-paste install command.
type JoinTokenResponse struct {
	TokenID       string `json:"token_id"`
	RawToken      string `json:"token"`
	ExpiresAt     int64  `json:"expires_at"`
	InstallScript string `json:"install_script"`
}

// AgentEnrollResult holds the signed Ed25519 client certificate bundle returned to an enrolling agent.
type AgentEnrollResult struct {
	NodeID          string `json:"node_id"`
	CACertPEM       string `json:"ca_cert_pem"`
	ClientCertPEM   string `json:"client_cert_pem"`
	ClientKeyPEM    string `json:"client_key_pem"`
	CertFingerprint string `json:"cert_fingerprint"`
	TunnelAddr      string `json:"tunnel_addr"`
}

// Hub terminates outbound mTLS + yamux connections from Managed Runtime & Build Agents.
type Hub struct {
	store     *db.DB
	CA        *InternalCA
	mu        sync.RWMutex
	sessions  map[string]*yamux.Session
	listener  net.Listener
	serverDNS []string
	serverIPs []net.IP
}

func NewHub(store *db.DB, ca *InternalCA) *Hub {
	return &Hub{
		store:    store,
		CA:       ca,
		sessions: map[string]*yamux.Session{},
	}
}

// SetServerSANs configures custom DNS names and IPs embedded into the Tunnel Hub mTLS server certificate.
func (h *Hub) SetServerSANs(dns []string, ips []net.IP) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.serverDNS = append([]string{}, dns...)
	h.serverIPs = append([]net.IP{}, ips...)
}

// ListenAndServe starts the mTLS + yamux server accepting outbound agent connections.
func (h *Hub) ListenAndServe(ctx context.Context, addr string) error {
	h.mu.RLock()
	dns := append([]string{}, h.serverDNS...)
	ips := append([]net.IP{}, h.serverIPs...)
	h.mu.RUnlock()
	serverCert, err := h.CA.IssueServerCert(dns, ips)
	if err != nil {
		return fmt.Errorf("issue hub server cert: %w", err)
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{serverCert},
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    h.CA.CertPool(),
	}
	ln, err := tls.Listen("tcp", addr, tlsCfg)
	if err != nil {
		return fmt.Errorf("listen mTLS tunnel %s: %w", addr, err)
	}
	h.mu.Lock()
	h.listener = ln
	h.mu.Unlock()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				return err
			}
		}
		go h.handleConn(ctx, conn)
	}
}

func (h *Hub) Addr() string {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.listener == nil {
		return ""
	}
	return h.listener.Addr().String()
}

func (h *Hub) handleConn(ctx context.Context, conn net.Conn) {
	tlsConn, ok := conn.(*tls.Conn)
	if !ok {
		_ = conn.Close()
		return
	}
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = conn.Close()
		return
	}
	state := tlsConn.ConnectionState()
	if len(state.PeerCertificates) == 0 {
		_ = conn.Close()
		return
	}
	nodeID := state.PeerCertificates[0].Subject.CommonName
	if nodeID == "" {
		_ = conn.Close()
		return
	}
	peerSum := sha256.Sum256(state.PeerCertificates[0].Raw)
	peerFP := hex.EncodeToString(peerSum[:])
	nodeRec, nerr := h.store.GetNode(ctx, nodeID)
	if nerr != nil || nodeRec.CertFingerprint == "" || nodeRec.CertFingerprint != peerFP {
		_ = tlsConn.Close()
		return
	}

	ycfg := yamux.DefaultConfig()
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = 15 * time.Second
	ycfg.ConnectionWriteTimeout = 45 * time.Second

	sess, err := yamux.Server(tlsConn, ycfg)
	if err != nil {
		_ = tlsConn.Close()
		return
	}

	h.mu.Lock()
	if prev, exists := h.sessions[nodeID]; exists {
		_ = prev.Close()
	}
	h.sessions[nodeID] = sess
	h.mu.Unlock()

	now := db.NowMillis()
	if node, err := h.store.GetNode(ctx, nodeID); err == nil {
		if node.Status != "maintenance" {
			node.Status = "online"
		}
		node.LastSeenAt = now
		_ = h.store.UpsertNode(ctx, node)
	}
	_, _ = h.store.Exec(ctx, `UPDATE endpoints SET status = 'online', last_check_at = ?, updated_at = ? WHERE node_id = ?`, now, now, nodeID)

	// Wait until session closes
	<-sess.CloseChan()

	wasCurrent := false
	h.mu.Lock()
	if cur, ok := h.sessions[nodeID]; ok && cur == sess {
		delete(h.sessions, nodeID)
		wasCurrent = true
	}
	h.mu.Unlock()

	if wasCurrent {
		if node, err := h.store.GetNode(context.Background(), nodeID); err == nil {
			if node.Status != "maintenance" {
				node.Status = "offline"
				_ = h.store.UpsertNode(context.Background(), node)
			}
		}
		_, _ = h.store.Exec(context.Background(), `UPDATE endpoints SET status = 'offline', updated_at = ? WHERE node_id = ?`, db.NowMillis(), nodeID)
	}
}

// IsConnected reports whether an active mTLS+yamux session exists for nodeID.
func (h *Hub) IsConnected(nodeID string) bool {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	return ok && !sess.IsClosed()
}

// ConnectedCount returns the number of currently active mTLS+yamux agent sessions.
func (h *Hub) ConnectedCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	cnt := 0
	for _, sess := range h.sessions {
		if sess != nil && !sess.IsClosed() {
			cnt++
		}
	}
	return cnt
}

// CallRPC opens a multiplexed yamux stream to nodeID and executes a typed JSON-RPC 2.0 call.
func (h *Hub) CallRPC(ctx context.Context, nodeID, method string, params any, result any) error {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok || sess.IsClosed() {
		return fmt.Errorf("node %q is not connected to tunnel hub", nodeID)
	}

	stream, err := sess.OpenStream()
	if err != nil {
		return fmt.Errorf("open yamux stream: %w", err)
	}
	defer stream.Close()

	if dl, ok := ctx.Deadline(); ok {
		_ = stream.SetDeadline(dl)
	} else if strings.HasPrefix(method, "compose.") || method == "docker.image_pull" || strings.HasPrefix(method, "backup.") {
		_ = stream.SetDeadline(time.Now().Add(5 * time.Minute))
	} else {
		_ = stream.SetDeadline(time.Now().Add(30 * time.Second))
	}

	rawParams, err := json.Marshal(params)
	if err != nil {
		return err
	}
	reqID := db.NewID()[:12]
	req := rpc.Request{
		JSONRPC: "2.0",
		ID:      reqID,
		Method:  method,
		Params:  rawParams,
	}
	if err := rpc.WriteLine(nil, stream, req); err != nil {
		return err
	}

	reader := bufio.NewReaderSize(stream, 2<<20)
	line, err := rpc.ReadLine(reader)
	if err != nil {
		return fmt.Errorf("read rpc response: %w", err)
	}
	var resp rpc.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode rpc response: %w", err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	if result != nil && len(resp.Result) > 0 {
		return json.Unmarshal(resp.Result, result)
	}
	return nil
}

// OpenStream opens a raw multiplexed yamux stream (for log streaming or PTY terminal attach).
func (h *Hub) OpenStream(nodeID string) (*yamux.Stream, error) {
	h.mu.RLock()
	sess, ok := h.sessions[nodeID]
	h.mu.RUnlock()
	if !ok || sess.IsClosed() {
		return nil, fmt.Errorf("node %q offline", nodeID)
	}
	return sess.OpenStream()
}

// CreateJoinToken mints a one-time onboarding token valid for 24h.
func (h *Hub) CreateJoinToken(ctx context.Context, orgID, nodeName, role, publicURL string) (*JoinTokenResponse, error) {
	if role == "" {
		role = "runtime"
	}
	rawBytes := make([]byte, 24)
	if _, err := rand.Read(rawBytes); err != nil {
		return nil, err
	}
	rawToken := "spt_" + base64.RawURLEncoding.EncodeToString(rawBytes)
	sum := sha256.Sum256([]byte(rawToken))
	hashHex := hex.EncodeToString(sum[:])

	now := db.NowMillis()
	exp := now + int64((24 * time.Hour).Milliseconds())
	id := db.NewID()

	_, err := h.store.Exec(ctx,
		`INSERT INTO join_tokens (id, org_id, node_name, role, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, orgID, nodeName, role, hashHex, exp, now,
	)
	if err != nil {
		return nil, fmt.Errorf("persist join token: %w", err)
	}
	installCmd := fmt.Sprintf("curl -fsSL '%s/api/v1/nodes/install.sh?token=%s' | sudo sh", publicURL, rawToken)
	return &JoinTokenResponse{
		TokenID:       id,
		RawToken:      rawToken,
		ExpiresAt:     exp,
		InstallScript: installCmd,
	}, nil
}

// EnrollAgent validates a one-time Join Token, registers the node, and signs an Ed25519 client certificate.
func (h *Hub) EnrollAgent(ctx context.Context, rawToken, tunnelAddr string) (*AgentEnrollResult, error) {
	sum := sha256.Sum256([]byte(rawToken))
	hashHex := hex.EncodeToString(sum[:])

	var tokID, orgID, nodeName, role string
	var exp int64
	var usedAt *int64
	err := h.store.QueryRow(ctx,
		`SELECT id, org_id, node_name, role, expires_at, used_at FROM join_tokens WHERE token_hash = ?`, hashHex,
	).Scan(&tokID, &orgID, &nodeName, &role, &exp, &usedAt)
	if err != nil {
		return nil, fmt.Errorf("invalid join token")
	}
	if usedAt != nil {
		return nil, fmt.Errorf("join token has already been used")
	}
	if db.NowMillis() > exp {
		return nil, fmt.Errorf("join token expired")
	}

	now := db.NowMillis()
	claimRes, err := h.store.Exec(ctx,
		`UPDATE join_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL AND expires_at >= ?`,
		now, tokID, now,
	)
	if err != nil {
		return nil, fmt.Errorf("claim join token: %w", err)
	}
	if aff, _ := claimRes.RowsAffected(); aff == 0 {
		return nil, fmt.Errorf("join token has already been used or expired")
	}

	nodeID := db.NewID()
	certPEM, keyPEM, fp, err := h.CA.IssueAgentCert(nodeID)
	if err != nil {
		return nil, fmt.Errorf("issue agent cert: %w", err)
	}

	node := &types.Node{
		ID:              nodeID,
		OrgID:           orgID,
		Name:            nodeName,
		Role:            role,
		Status:          "pending",
		CertFingerprint: fp,
		LastSeenAt:      db.NowMillis(),
		Metadata:        map[string]string{"mode": "outbound_mtls"},
	}
	if err := h.store.UpsertNode(ctx, node); err != nil {
		return nil, err
	}
	var linkedEpID string
	if err := h.store.QueryRow(ctx, `SELECT endpoint_id FROM endpoint_join_links WHERE token_id = ?`, tokID).Scan(&linkedEpID); err == nil && linkedEpID != "" {
		_, _ = h.store.Exec(ctx, `UPDATE endpoints SET node_id = ?, updated_at = ? WHERE id = ?`, nodeID, db.NowMillis(), linkedEpID)
	}

	return &AgentEnrollResult{
		NodeID:          nodeID,
		CACertPEM:       string(h.CA.CACertPEM),
		ClientCertPEM:   string(certPEM),
		ClientKeyPEM:    string(keyPEM),
		CertFingerprint: fp,
		TunnelAddr:      tunnelAddr,
	}, nil
}
