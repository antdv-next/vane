package host

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
)

const remoteProtocolVersion = "x-chat-remote/v1"

// b64uEncode encodes raw bytes as unpadded base64url.
func b64uEncode(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

// b64uDecode decodes unpadded base64url bytes.
func b64uDecode(s string) ([]byte, error) {
	return base64.RawURLEncoding.DecodeString(strings.TrimSpace(s))
}

// remoteFingerprint returns a human-verifiable XXXX-XXXX-XXXX fingerprint of a 32-byte public key.
func remoteFingerprint(pub []byte) string {
	sum := sha256.Sum256(pub)
	h := strings.ToUpper(hex.EncodeToString(sum[:6]))
	return h[0:4] + "-" + h[4:8] + "-" + h[8:12]
}

// remoteDeviceID deterministically derives a 128-bit lowercase hex device ID from a
// host's 32-byte Ed25519 public key so stateless relays can verify deviceId ownership
// without storing any mutable TOFU state.
func remoteDeviceID(pub []byte) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:16])
}

// remoteTranscript computes the canonical SHA-256 transcript binding both identities,
// ephemeral X25519 keys, and random nonces.
func remoteTranscript(clientPub, clientEph, clientNonce, hostPub, serverEph, serverNonce []byte) ([]byte, error) {
	if len(clientPub) != ed25519.PublicKeySize ||
		len(clientEph) != 32 ||
		len(clientNonce) != 16 ||
		len(hostPub) != ed25519.PublicKeySize ||
		len(serverEph) != 32 ||
		len(serverNonce) != 16 {
		return nil, errors.New("invalid handshake parameter lengths")
	}
	h := sha256.New()
	h.Write([]byte(remoteProtocolVersion))
	h.Write(clientPub)
	h.Write(clientEph)
	h.Write(clientNonce)
	h.Write(hostPub)
	h.Write(serverEph)
	h.Write(serverNonce)
	return h.Sum(nil), nil
}

// remoteAgentTranscript computes a domain-separated SHA-256 transcript for the
// external Agent gateway branch (clientKind == "agent") so agent handshakes can
// never be cross-replayed against human remote-control handshakes.
func remoteAgentTranscript(clientPub, clientEph, clientNonce, hostPub, serverEph, serverNonce []byte) ([]byte, error) {
	if len(clientPub) != ed25519.PublicKeySize ||
		len(clientEph) != 32 ||
		len(clientNonce) != 16 ||
		len(hostPub) != ed25519.PublicKeySize ||
		len(serverEph) != 32 ||
		len(serverNonce) != 16 {
		return nil, errors.New("invalid agent handshake parameter lengths")
	}
	h := sha256.New()
	h.Write([]byte(remoteProtocolVersion + "/agent"))
	h.Write(clientPub)
	h.Write(clientEph)
	h.Write(clientNonce)
	h.Write(hostPub)
	h.Write(serverEph)
	h.Write(serverNonce)
	return h.Sum(nil), nil
}

func remoteSignTranscript(priv ed25519.PrivateKey, role string, transcript []byte) []byte {
	msg := make([]byte, 0, len(role)+1+len(transcript))
	msg = append(msg, role...)
	msg = append(msg, ':')
	msg = append(msg, transcript...)
	return ed25519.Sign(priv, msg)
}

func remoteVerifyTranscript(pub ed25519.PublicKey, role string, transcript, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	msg := make([]byte, 0, len(role)+1+len(transcript))
	msg = append(msg, role...)
	msg = append(msg, ':')
	msg = append(msg, transcript...)
	return ed25519.Verify(pub, msg, sig)
}

type remoteSessionKeys struct {
	c2sKey    []byte
	s2cKey    []byte
	c2sIvBase []byte
	s2cIvBase []byte
}

func deriveRemoteSessionKeys(myEph *ecdh.PrivateKey, peerEphRaw, transcript []byte) (*remoteSessionKeys, error) {
	return deriveSessionKeysWithScope(myEph, peerEphRaw, transcript, remoteProtocolVersion)
}

func deriveRemoteAgentSessionKeys(myEph *ecdh.PrivateKey, peerEphRaw, transcript []byte) (*remoteSessionKeys, error) {
	return deriveSessionKeysWithScope(myEph, peerEphRaw, transcript, remoteProtocolVersion+"/agent")
}

func deriveSessionKeysWithScope(myEph *ecdh.PrivateKey, peerEphRaw, transcript []byte, scope string) (*remoteSessionKeys, error) {
	peerEph, err := ecdh.X25519().NewPublicKey(peerEphRaw)
	if err != nil {
		return nil, fmt.Errorf("invalid peer ephemeral key: %w", err)
	}
	shared, err := myEph.ECDH(peerEph)
	if err != nil {
		return nil, fmt.Errorf("x25519 key agreement failed: %w", err)
	}
	c2sKey, err := hkdf.Key(sha256.New, shared, transcript, scope+"/c2s", 32)
	if err != nil {
		return nil, err
	}
	s2cKey, err := hkdf.Key(sha256.New, shared, transcript, scope+"/s2c", 32)
	if err != nil {
		return nil, err
	}
	c2sIvBase, err := hkdf.Key(sha256.New, shared, transcript, scope+"/c2s-iv", 12)
	if err != nil {
		return nil, err
	}
	s2cIvBase, err := hkdf.Key(sha256.New, shared, transcript, scope+"/s2c-iv", 12)
	if err != nil {
		return nil, err
	}
	return &remoteSessionKeys{
		c2sKey:    c2sKey,
		s2cKey:    s2cKey,
		c2sIvBase: c2sIvBase,
		s2cIvBase: s2cIvBase,
	}, nil
}

// e2eeCipher encrypts/decrypts framed messages with AES-256-GCM using TLS 1.3-style
// XOR-sequence nonces and strict monotonic sequence checks to prevent replay and tampering.
type e2eeCipher struct {
	sendMu   sync.Mutex
	sendAEAD cipher.AEAD
	sendIV   [12]byte
	sendSeq  uint64

	recvMu   sync.Mutex
	recvAEAD cipher.AEAD
	recvIV   [12]byte
	recvSeq  uint64
}

func newE2EECipher(sendKey, sendIV, recvKey, recvIV []byte) (*e2eeCipher, error) {
	sb, err := aes.NewCipher(sendKey)
	if err != nil {
		return nil, err
	}
	sa, err := cipher.NewGCM(sb)
	if err != nil {
		return nil, err
	}
	rb, err := aes.NewCipher(recvKey)
	if err != nil {
		return nil, err
	}
	ra, err := cipher.NewGCM(rb)
	if err != nil {
		return nil, err
	}
	c := &e2eeCipher{
		sendAEAD: sa,
		sendSeq:  1,
		recvAEAD: ra,
		recvSeq:  1,
	}
	copy(c.sendIV[:], sendIV)
	copy(c.recvIV[:], recvIV)
	return c, nil
}

func newHostE2EECipher(k *remoteSessionKeys) (*e2eeCipher, error) {
	return newE2EECipher(k.s2cKey, k.s2cIvBase, k.c2sKey, k.c2sIvBase)
}

func newClientE2EECipher(k *remoteSessionKeys) (*e2eeCipher, error) {
	return newE2EECipher(k.c2sKey, k.c2sIvBase, k.s2cKey, k.s2cIvBase)
}

func makeFrameNonce(base [12]byte, seq uint64) [12]byte {
	var nonce [12]byte
	copy(nonce[:], base[:])
	var seqBuf [8]byte
	binary.BigEndian.PutUint64(seqBuf[:], seq)
	for i := 0; i < 8; i++ {
		nonce[4+i] ^= seqBuf[i]
	}
	return nonce
}

// Seal encrypts plaintext into `[8B big-endian seq][AES-256-GCM ciphertext+tag]`.
func (c *e2eeCipher) Seal(plaintext []byte) []byte {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	seq := c.sendSeq
	c.sendSeq++
	nonce := makeFrameNonce(c.sendIV, seq)
	var aad [8]byte
	binary.BigEndian.PutUint64(aad[:], seq)
	out := make([]byte, 8, 8+len(plaintext)+c.sendAEAD.Overhead())
	copy(out[:8], aad[:])
	return c.sendAEAD.Seal(out, nonce[:], plaintext, aad[:])
}

// Open verifies the sequence number, authenticates, and decrypts a framed message.
func (c *e2eeCipher) Open(frame []byte) ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	if len(frame) < 8+c.recvAEAD.Overhead() {
		return nil, errors.New("encrypted frame too short")
	}
	seq := binary.BigEndian.Uint64(frame[:8])
	if seq != c.recvSeq {
		return nil, fmt.Errorf("unexpected frame sequence: got %d, want %d", seq, c.recvSeq)
	}
	nonce := makeFrameNonce(c.recvIV, seq)
	plaintext, err := c.recvAEAD.Open(nil, nonce[:], frame[8:], frame[:8])
	if err != nil {
		return nil, fmt.Errorf("decrypt frame failed: %w", err)
	}
	c.recvSeq++
	return plaintext, nil
}

func randomBytes(n int) ([]byte, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// generatePairCode returns a human-readable 8-character pairing code like ABCD-EFGH.
func generatePairCode() (string, error) {
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	raw, err := randomBytes(8)
	if err != nil {
		return "", err
	}
	buf := make([]byte, 9)
	for i := 0; i < 8; i++ {
		idx := i
		if i >= 4 {
			idx = i + 1
		}
		buf[idx] = alphabet[int(raw[i])%len(alphabet)]
	}
	buf[4] = '-'
	return string(buf), nil
}

func normalizePairCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}
