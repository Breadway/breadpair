// Package link is the encrypted message layer between the laptop and the
// companion. It does no I/O: Bluetooth carries the chunks it produces.
//
// Both sides hold a 32-byte key exchanged over USB by `phone pair`. Each
// connection starts with a hello from either side carrying a fresh nonce, and
// the two nonces and the key give one AES-256-GCM key per direction. Counters
// must arrive in order, so a replayed or dropped message ends the session.
//
// android/src/dev/breadway/breadpair/Link.java is the other half.
package link

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	Version    = 2
	KeySize    = 32
	MaxMessage = 64 << 10

	nonceSize   = 16
	counterSize = 8

	typeHello  = 1
	typeSealed = 2

	lastChunk = 0x80
)

// Role says which end of the link this is. It picks the key per direction.
type Role int

const (
	Laptop Role = iota
	Phone
)

// Session is one connection. Make a new one for every reconnect.
type Session struct {
	key   []byte
	role  Role
	nonce [nonceSize]byte
	send  cipher.AEAD
	recv  cipher.AEAD
	sendN uint64
	recvN uint64
}

func New(key []byte, role Role) (*Session, error) {
	var nonce [nonceSize]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	return newSession(key, role, nonce)
}

func newSession(key []byte, role Role, nonce [nonceSize]byte) (*Session, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("link key is %d bytes, want %d", len(key), KeySize)
	}
	return &Session{key: key, role: role, nonce: nonce}, nil
}

// Hello is the first message each side sends.
func (s *Session) Hello() []byte {
	return append([]byte{typeHello, Version}, s.nonce[:]...)
}

// Ready reports whether the peer's hello has arrived. It does not prove the
// peer holds the key: only a message that opens does.
func (s *Session) Ready() bool { return s.recv != nil }

// Seal encrypts one message.
func (s *Session) Seal(plain []byte) ([]byte, error) {
	if s.send == nil {
		return nil, errors.New("link has no hello from the peer yet")
	}
	out := make([]byte, 1+counterSize, 1+counterSize+len(plain)+s.send.Overhead())
	out[0] = typeSealed
	binary.BigEndian.PutUint64(out[1:], s.sendN)
	out = s.send.Seal(out, gcmNonce(s.sendN), plain, out[:1+counterSize])
	if len(out) > MaxMessage {
		return nil, fmt.Errorf("message is %d bytes, limit %d", len(out), MaxMessage)
	}
	s.sendN++
	return out, nil
}

// Open handles one message. A hello returns nil. Any error is fatal to the
// session.
func (s *Session) Open(msg []byte) ([]byte, error) {
	if len(msg) == 0 {
		return nil, errors.New("empty message")
	}
	switch msg[0] {
	case typeHello:
		return nil, s.handshake(msg)
	case typeSealed:
		if s.recv == nil {
			return nil, errors.New("sealed message before hello")
		}
		if len(msg) < 1+counterSize {
			return nil, errors.New("sealed message is truncated")
		}
		n := binary.BigEndian.Uint64(msg[1:])
		if n != s.recvN {
			return nil, fmt.Errorf("message %d arrived, expected %d", n, s.recvN)
		}
		plain, err := s.recv.Open(nil, gcmNonce(n), msg[1+counterSize:], msg[:1+counterSize])
		if err != nil {
			return nil, errors.New("message did not authenticate; pair the phone again")
		}
		s.recvN++
		return plain, nil
	}
	return nil, fmt.Errorf("unknown message type %d", msg[0])
}

func (s *Session) handshake(msg []byte) error {
	if s.recv != nil {
		return errors.New("second hello in one session")
	}
	if len(msg) != 2+nonceSize {
		return errors.New("hello has the wrong length")
	}
	if msg[1] != Version {
		return fmt.Errorf("peer speaks link version %d, this build speaks %d", msg[1], Version)
	}
	laptop, phone := s.nonce[:], msg[2:]
	if s.role == Phone {
		laptop, phone = phone, laptop
	}
	salt := append(append([]byte{}, laptop...), phone...)
	fromLaptop, err := aead(s.key, salt, "breadpair 2 laptop to phone")
	if err != nil {
		return err
	}
	fromPhone, err := aead(s.key, salt, "breadpair 2 phone to laptop")
	if err != nil {
		return err
	}
	if s.role == Laptop {
		s.send, s.recv = fromLaptop, fromPhone
	} else {
		s.send, s.recv = fromPhone, fromLaptop
	}
	return nil
}

func aead(key, salt []byte, info string) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, key, salt, info, KeySize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func gcmNonce(n uint64) []byte {
	out := make([]byte, 12)
	binary.BigEndian.PutUint64(out[4:], n)
	return out
}

// Split cuts a message into chunks of at most size bytes. The first byte of a
// chunk is its index modulo 128, with the top bit set on the last one.
func Split(msg []byte, size int) [][]byte {
	if size < 2 {
		size = 2
	}
	var out [][]byte
	for i := 0; ; i++ {
		n := min(size-1, len(msg))
		chunk := append([]byte{byte(i & 0x7f)}, msg[:n]...)
		msg = msg[n:]
		if len(msg) == 0 {
			chunk[0] |= lastChunk
			return append(out, chunk)
		}
		out = append(out, chunk)
	}
}

// Joiner puts chunks back together.
type Joiner struct {
	buf  []byte
	next int
}

// Add takes one chunk and returns the message once the last chunk is in.
func (j *Joiner) Add(chunk []byte) (msg []byte, done bool, err error) {
	if len(chunk) == 0 {
		return nil, false, errors.New("empty chunk")
	}
	if int(chunk[0]&0x7f) != j.next&0x7f {
		return nil, false, fmt.Errorf("chunk %d arrived, expected %d", chunk[0]&0x7f, j.next&0x7f)
	}
	if len(j.buf)+len(chunk)-1 > MaxMessage {
		return nil, false, errors.New("message is too long")
	}
	j.buf = append(j.buf, chunk[1:]...)
	j.next++
	if chunk[0]&lastChunk == 0 {
		return nil, false, nil
	}
	msg = j.buf
	j.buf, j.next = nil, 0
	return msg, true, nil
}
