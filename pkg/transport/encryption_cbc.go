package transport

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
)

const (
	cbcKeyIterations  = 210_000
	cbcEncryptionSalt = "mcpq2enc"
	cbcMACSalt        = "mcpq2mac"
	cbcTagSize        = 32
)

var cbcEncoding = base64.StdEncoding.Strict()

func newCBCKeys(key string) (cipher.Block, []byte, error) {
	// Base64 preserves the configured key bytes when OpenSSL reads a passphrase line.
	password := base64.StdEncoding.EncodeToString([]byte(key))
	encryptionKey, err := pbkdf2.Key(sha512.New, password, []byte(cbcEncryptionSalt), cbcKeyIterations, 32)
	if err != nil {
		return nil, nil, err
	}
	block, err := aes.NewCipher(encryptionKey)
	if err != nil {
		return nil, nil, err
	}
	macKey, err := pbkdf2.Key(sha512.New, password, []byte(cbcMACSalt), cbcKeyIterations, 32)
	return block, macKey, err
}

// cbcTag implements the A256CBC-HS512 authentication input from RFC 7518 §5.2.
func (c lineCodec) cbcTag(iv, ciphertext []byte) []byte {
	mac := hmac.New(sha512.New, c.macKey)
	mac.Write(c.direction)
	mac.Write(iv)
	mac.Write(ciphertext)
	var bits [8]byte
	binary.BigEndian.PutUint64(bits[:], uint64(len(c.direction))*8)
	mac.Write(bits[:])
	return mac.Sum(nil)[:cbcTagSize]
}

func (c lineCodec) encode(msg []byte) []byte {
	if c.cbc == nil {
		return msg
	}
	var iv [aes.BlockSize]byte
	rand.Read(iv[:])
	padding := aes.BlockSize - len(msg)%aes.BlockSize
	ciphertext := make([]byte, len(msg)+padding)
	copy(ciphertext, msg)
	for i := len(msg); i < len(ciphertext); i++ {
		ciphertext[i] = byte(padding)
	}
	cipher.NewCBCEncrypter(c.cbc, iv[:]).CryptBlocks(ciphertext, ciphertext)
	line := make([]byte, 0, len(encryptedPrefix)+hex.EncodedLen(len(iv)+cbcTagSize)+cbcEncoding.EncodedLen(len(ciphertext))+3)
	line = append(line, encryptedPrefix...)
	line = hex.AppendEncode(line, iv[:])
	line = append(line, ':')
	line = cbcEncoding.AppendEncode(line, ciphertext)
	line = append(line, ':')
	line = hex.AppendEncode(line, c.cbcTag(iv[:], ciphertext))
	return append(line, '"')
}

func (c lineCodec) decodeCBC(payload []byte) ([]byte, error) {
	ivHex, rest, _ := bytes.Cut(payload, []byte(":"))
	encoded, tagHex, _ := bytes.Cut(rest, []byte(":"))
	if len(ivHex) != hex.EncodedLen(aes.BlockSize) || len(tagHex) != hex.EncodedLen(cbcTagSize) {
		return nil, errAuthentication
	}
	var iv [aes.BlockSize]byte
	if _, err := hex.Decode(iv[:], ivHex); err != nil {
		return nil, errAuthentication
	}
	var tag [cbcTagSize]byte
	if _, err := hex.Decode(tag[:], tagHex); err != nil {
		return nil, errAuthentication
	}
	ciphertext, err := cbcEncoding.AppendDecode(nil, encoded)
	if err != nil || len(ciphertext) == 0 || len(ciphertext)%aes.BlockSize != 0 ||
		!hmac.Equal(tag[:], c.cbcTag(iv[:], ciphertext)) {
		return nil, errAuthentication
	}
	cipher.NewCBCDecrypter(c.cbc, iv[:]).CryptBlocks(ciphertext, ciphertext)
	padding := ciphertext[len(ciphertext)-1]
	if padding == 0 || padding > aes.BlockSize {
		return nil, errors.New("invalid authenticated queue padding")
	}
	end := len(ciphertext) - int(padding)
	for _, value := range ciphertext[end:] {
		if value != padding {
			return nil, errors.New("invalid authenticated queue padding")
		}
	}
	return ciphertext[:end], nil
}
