package account

import (
	"bytes"
	"crypto"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	openpgp "github.com/ProtonMail/go-crypto/openpgp/v2"
)

const (
	MaxRecoveryPublicKey     = 16 << 10
	MaxRecoverySignedMessage = 16 << 10

	recoveryCleartextMarker = "-----BEGIN PGP SIGNED MESSAGE-----"
	recoverySignatureMarker = "-----BEGIN PGP SIGNATURE-----"

	// OpenPGP packet tags, RFC 9580 section 4.3.
	recoverySignatureTag    = 2
	recoveryPrimaryKeyTag   = 6
	recoveryUserIDTag       = 13
	recoveryPublicSubkeyTag = 14
	recoveryUserAttrTag     = 17
)

var (
	errRecoveryPublicKey = errors.New("无效的 PGP 恢复公钥")
	errRecoverySignature = errors.New("PGP 恢复签名无效")
)

// NormalizeRecoveryPublicKey validates the structure of one transferable public
// key and returns canonical ASCII armor and its full uppercase fingerprint.
// Signing authority, revocations and expiration are checked when verifying a
// challenge, not here: a formerly usable key may still be stored when it expires.
func NormalizeRecoveryPublicKey(armored string) (canonical, fingerprint string, err error) {
	entity, raw := parseRecoveryPublicKey(armored)
	if entity == nil {
		return "", "", errRecoveryPublicKey
	}
	// Preserve the validated certificate, including user attributes and all
	// revocations, while stripping untrusted armor headers and line formatting.
	var out strings.Builder
	w, err := armor.EncodeWithChecksumOption(&out, openpgp.PublicKeyType, nil, false)
	if err != nil {
		return "", "", errRecoveryPublicKey
	}
	if _, err = w.Write(raw); err != nil {
		return "", "", errRecoveryPublicKey
	}
	if err = w.Close(); err != nil || out.Len() > MaxRecoveryPublicKey {
		return "", "", errRecoveryPublicKey
	}
	return out.String(), strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint)), nil
}

// VerifyRecoverySignature accepts one OpenPGP cleartext signature, such as GPG
// --clearsign output. The challenge is printable ASCII with LF separators, no
// terminal newline and no trailing spaces on any line. Pasted armor can use
// LF or CRLF. The signing key must belong to the supplied pinned certificate.
func VerifyRecoverySignature(publicKey, challenge, signedMessage string, now time.Time) error {
	if now.IsZero() || len(signedMessage) > MaxRecoverySignedMessage || len(challenge) >= len(signedMessage) ||
		!recoveryASCII(challenge) || challenge == "" || strings.HasSuffix(challenge, "\n") {
		return errRecoverySignature
	}
	message := strings.ReplaceAll(signedMessage, "\r\n", "\n")
	if !recoveryASCII(message) || !strings.HasPrefix(message, recoveryCleartextMarker+"\n") {
		return errRecoverySignature
	}
	header, body, ok := strings.Cut(message, "\n\n")
	escaped, signatureArmor, found := strings.Cut(body, "\n"+recoverySignatureMarker+"\n")
	if !ok || !found {
		return errRecoverySignature
	}
	for line := range strings.SplitSeq(escaped, "\n") {
		plainLine, dashed := strings.CutPrefix(line, "- ")
		if strings.HasSuffix(plainLine, " ") || (!dashed && strings.HasPrefix(plainLine, "-")) {
			return errRecoverySignature
		}
	}
	raw := decodeRecoveryArmor(recoverySignatureMarker+"\n"+signatureArmor, openpgp.SignatureType)
	parsed, rest := readRecoveryPacket(raw)
	sig, ok := parsed.(*packet.Signature)
	if !ok || len(rest) != 0 || sig.SigType != packet.SigTypeText {
		return errRecoverySignature
	}
	hash := recoveryHashName(sig.Hash)
	if hash == "" || (header != recoveryCleartextMarker && header != recoveryCleartextMarker+"\nHash: "+hash) {
		return errRecoverySignature
	}
	block, trailing := clearsign.Decode([]byte(message))
	if block == nil || len(trailing) != 0 || string(block.Plaintext) != challenge {
		return errRecoverySignature
	}
	entity, _ := parseRecoveryPublicKey(publicKey)
	if entity == nil {
		return errRecoverySignature
	}
	cfg := &packet.Config{
		Time: func() time.Time { return now },
		RejectHashAlgorithms: map[crypto.Hash]bool{
			crypto.MD5: true, crypto.SHA1: true, crypto.RIPEMD160: true,
		},
	}
	verified, err := openpgp.VerifyDetachedSignatureReader(openpgp.EntityList{entity}, bytes.NewReader(block.Bytes), bytes.NewReader(raw), cfg)
	if err != nil {
		return errRecoverySignature
	}
	if _, err = io.Copy(io.Discard, verified.UnverifiedBody); err != nil || verified.SignatureError != nil ||
		verified.SignedBy == nil || !sig.CheckKeyIdOrFingerprint(verified.SignedBy.PublicKey) {
		return errRecoverySignature
	}
	// V2 verifies the signing key at the signature's creation time. Require
	// the same signing key to be usable now as well, even if a signature was
	// backdated to before a soft revocation or expiration.
	current, ok := entity.SigningKeyById(now, verified.SignedBy.PublicKey.KeyId, cfg)
	if !ok || !bytes.Equal(current.PublicKey.Fingerprint, verified.SignedBy.PublicKey.Fingerprint) {
		return errRecoverySignature
	}
	if backsig := current.SelfSignature.EmbeddedSignature; backsig != nil && cfg.RejectHashAlgorithm(backsig.Hash) {
		return errRecoverySignature
	}
	return nil
}

func parseRecoveryPublicKey(armored string) (*openpgp.Entity, []byte) {
	if len(armored) > MaxRecoveryPublicKey {
		return nil, nil
	}
	raw := decodeRecoveryArmor(strings.ReplaceAll(armored, "\r\n", "\n"), openpgp.PublicKeyType)
	// ReadEntity permits unknown packets and ignores mispositioned signatures.
	// Validate the transferable public key framing before calling it.
	var section uint8
	var binding bool
	for remaining := raw; len(remaining) != 0; {
		p, rest := readRecoveryPacket(remaining)
		remaining = rest
		if section == 0 {
			key, ok := p.(*packet.PublicKey)
			if !ok || key.IsSubkey {
				return nil, nil
			}
			section = recoveryPrimaryKeyTag
			continue
		}
		switch p := p.(type) {
		case *packet.PublicKey:
			if !p.IsSubkey || (section == recoveryPublicSubkeyTag && !binding) {
				return nil, nil
			}
			section, binding = recoveryPublicSubkeyTag, false
		case *packet.UserId, *packet.UserAttribute:
			if section == recoveryPublicSubkeyTag {
				return nil, nil
			}
			section = recoveryUserIDTag
		case *packet.Signature:
			switch section {
			case recoveryPrimaryKeyTag:
				if p.SigType != packet.SigTypeDirectSignature && p.SigType != packet.SigTypeKeyRevocation {
					return nil, nil
				}
			case recoveryUserIDTag:
				switch p.SigType {
				case packet.SigTypeGenericCert, packet.SigTypePersonaCert, packet.SigTypeCasualCert,
					packet.SigTypePositiveCert, packet.SigTypeCertificationRevocation:
				default:
					return nil, nil
				}
			case recoveryPublicSubkeyTag:
				if p.SigType != packet.SigTypeSubkeyBinding && p.SigType != packet.SigTypeSubkeyRevocation {
					return nil, nil
				}
				binding = binding || p.SigType == packet.SigTypeSubkeyBinding
			}
		default:
			return nil, nil
		}
	}
	if section == 0 || (section == recoveryPublicSubkeyTag && !binding) {
		return nil, nil
	}
	entity, err := openpgp.ReadEntity(packet.NewReader(bytes.NewReader(raw)))
	if err != nil {
		return nil, nil
	}
	return entity, raw
}

// readRecoveryPacket reads a bounded packet without tolerating skipped tags,
// truncated framing, indeterminate lengths, or extra material in its body.
func readRecoveryPacket(raw []byte) (packet.Packet, []byte) {
	if len(raw) < 2 || raw[0]&0x80 == 0 ||
		(raw[0]&0x40 == 0 && raw[0]&3 == 3) ||
		(raw[0]&0x40 != 0 && raw[1] >= 224 && raw[1] < 255) {
		return nil, nil
	}
	input := bytes.NewReader(raw)
	opaque, err := packet.NewOpaqueReader(input).Next()
	if err != nil || len(opaque.Contents) == 0 {
		return nil, nil
	}
	switch opaque.Tag {
	case recoverySignatureTag:
		if !boundedRecoverySignature(opaque.Contents, false) {
			return nil, nil
		}
	case recoveryPrimaryKeyTag, recoveryPublicSubkeyTag:
		body := opaque.Contents
		if body[0] == 6 && (len(body) < 10 || binary.BigEndian.Uint32(body[6:10]) != uint32(len(body)-10)) {
			return nil, nil
		}
	case recoveryUserIDTag, recoveryUserAttrTag:
	default: // This includes both secret-key tags, even under public armor.
		return nil, nil
	}
	size := len(raw) - input.Len()
	wire := bytes.NewReader(raw[:size])
	p, err := packet.Read(wire)
	if err != nil || wire.Len() != 0 {
		return nil, nil
	}
	return p, raw[size:]
}

// V6 signature subpacket lengths are 32-bit. The library allocates based on
// them before reading, so bound them (and embedded cross-signatures) against
// the actual packet body, not just the HTTP/armor input limit.
func boundedRecoverySignature(body []byte, embedded bool) bool {
	if len(body) < 4 || (body[0] != 4 && body[0] != 6) ||
		(embedded && packet.SignatureType(body[1]) != packet.SigTypePrimaryKeyBinding) {
		return false
	}
	sigType := packet.SignatureType(body[1])
	lengthBytes := 2
	if body[0] == 6 {
		lengthBytes = 4
	}
	body = body[4:]
	for range 2 { // Hashed and unhashed subpacket lists.
		if len(body) < lengthBytes {
			return false
		}
		length := uint32(binary.BigEndian.Uint16(body))
		if lengthBytes == 4 {
			length = binary.BigEndian.Uint32(body)
		}
		body = body[lengthBytes:]
		if length > uint32(len(body)) {
			return false
		}
		subpackets, err := packet.OpaqueSubpackets(body[:length])
		if err != nil {
			return false
		}
		for _, sub := range subpackets {
			switch sub.SubType & 0x7f {
			case 4: // Exportable Certification has a mandatory one-byte value.
				if len(sub.Contents) != 1 {
					return false
				}
			case 32: // Embedded Signature is used only for a subkey cross-signature.
				if embedded || sigType != packet.SigTypeSubkeyBinding || !boundedRecoverySignature(sub.Contents, true) {
					return false
				}
				// The library only parses the embedded body and would leave
				// any extra octets unread. Require full consumption as for
				// a top-level packet.
				inner := packet.OpaquePacket{Tag: recoverySignatureTag, Contents: sub.Contents}
				var wire bytes.Buffer
				if err := inner.Serialize(&wire); err != nil {
					return false
				}
				if _, err := packet.Read(&wire); err != nil || wire.Len() != 0 {
					return false
				}
			}
		}
		body = body[length:]
	}
	return true
}

// Decode exactly one armor block. The library's armor decoder deliberately
// ignores prefixes, reads ahead, and stops at a checksum line, so it cannot
// check exclusivity of an uploaded block. A legacy CRC24 is optional.
func decodeRecoveryArmor(text, typ string) []byte {
	if !recoveryASCII(text) {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 4 || lines[0] != "-----BEGIN "+typ+"-----" || lines[len(lines)-1] != "-----END "+typ+"-----" {
		return nil
	}
	lines = lines[1 : len(lines)-1]
	for len(lines) > 0 && lines[0] != "" {
		name, _, ok := strings.Cut(lines[0], ": ")
		if !ok || name == "" || strings.ContainsAny(name, " :") {
			return nil
		}
		lines = lines[1:]
	}
	if len(lines) < 2 {
		return nil
	}
	lines = lines[1:]
	if checksum, ok := strings.CutPrefix(lines[len(lines)-1], "="); ok {
		if len(checksum) != 4 {
			return nil
		}
		if _, err := base64.StdEncoding.Strict().DecodeString(checksum); err != nil || strings.Contains(checksum, "=") {
			return nil
		}
		lines = lines[:len(lines)-1]
	}
	for _, line := range lines {
		if line == "" || len(line) > 76 {
			return nil
		}
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(strings.Join(lines, ""))
	if err != nil {
		return nil
	}
	return decoded
}

func recoveryASCII(text string) bool {
	for i := 0; i < len(text); i++ {
		if ch := text[i]; ch != '\n' && (ch < ' ' || ch > '~') {
			return false
		}
	}
	return true
}

func recoveryHashName(hash crypto.Hash) string {
	switch hash {
	case crypto.SHA256:
		return "SHA256"
	case crypto.SHA384:
		return "SHA384"
	case crypto.SHA512:
		return "SHA512"
	case crypto.SHA3_256:
		return "SHA3-256"
	case crypto.SHA3_512:
		return "SHA3-512"
	}
	return ""
}
