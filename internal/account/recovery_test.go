package account

import (
	"bytes"
	"crypto"
	"encoding/hex"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	openpgp "github.com/ProtonMail/go-crypto/openpgp/v2"
)

const recoveryTestChallenge = "OBVAULT-PASSWORD-RECOVERY/v1\norigin: https://blog.example\n- test dash escaping\nFrom a signing fixture\nnonce: XYZ123"

var recoveryTestTime = time.Date(2024, 6, 14, 12, 0, 0, 0, time.UTC)

func recoveryTestConfig(when time.Time, v6 bool) *packet.Config {
	algo := packet.PubKeyAlgoEdDSA
	if v6 {
		algo = packet.PubKeyAlgoEd25519
	}
	return &packet.Config{Time: func() time.Time { return when }, Algorithm: algo, V6Keys: v6}
}

func recoveryTestEntity(t *testing.T, cfg *packet.Config) *openpgp.Entity {
	t.Helper()
	entity, err := openpgp.NewEntity("Recovery Fixture", "", "recovery@example.test", cfg)
	if err != nil {
		t.Fatal(err)
	}
	return entity
}

func recoveryTestPublicKey(t *testing.T, entity *openpgp.Entity) string {
	t.Helper()
	var raw bytes.Buffer
	if err := entity.Serialize(&raw); err != nil {
		t.Fatal(err)
	}
	return recoveryTestArmor(t, openpgp.PublicKeyType, raw.Bytes(), nil)
}

func recoveryTestArmor(t *testing.T, typ string, raw []byte, headers map[string]string) string {
	t.Helper()
	var out strings.Builder
	w, err := armor.Encode(&out, typ, headers)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func recoveryTestSign(t *testing.T, key *packet.PrivateKey, challenge string, cfg *packet.Config) string {
	t.Helper()
	var out strings.Builder
	w, err := clearsign.Encode(&out, key, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(w, challenge); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestNormalizeRecoveryPublicKey(t *testing.T) {
	entity := recoveryTestEntity(t, recoveryTestConfig(recoveryTestTime, false))
	expectedFingerprint := strings.ToUpper(hex.EncodeToString(entity.PrimaryKey.Fingerprint))
	plain := recoveryTestPublicKey(t, entity)
	var raw bytes.Buffer
	if err := entity.Serialize(&raw); err != nil {
		t.Fatal(err)
	}
	input := recoveryTestArmor(t, openpgp.PublicKeyType, raw.Bytes(), map[string]string{"Comment": "untrusted armor metadata"})
	canonical, fingerprint, err := NormalizeRecoveryPublicKey(strings.ReplaceAll(input, "\n", "\r\n"))
	if err != nil || fingerprint != expectedFingerprint || strings.Contains(canonical, "untrusted") {
		t.Fatalf("normalization: fingerprint=%q err=%v", fingerprint, err)
	}
	canonicalAgain, fpAgain, err := NormalizeRecoveryPublicKey(canonical)
	if err != nil || canonicalAgain != canonical || fpAgain != fingerprint {
		t.Fatal("canonical armor did not round-trip")
	}

	var secret, subSecret bytes.Buffer
	if err := entity.SerializePrivateWithoutSigning(&secret, nil); err != nil {
		t.Fatal(err)
	}
	if err := entity.Subkeys[0].PrivateKey.Serialize(&subSecret); err != nil {
		t.Fatal(err)
	}
	combine := func(tail []byte) string {
		return recoveryTestArmor(t, openpgp.PublicKeyType, append(bytes.Clone(raw.Bytes()), tail...), nil)
	}
	for name, value := range map[string]string{
		"two armored blocks":     plain + "\n" + plain,
		"two transferable keys":  combine(raw.Bytes()),
		"prefix junk":            "private details\n" + plain,
		"suffix junk":            plain + "\nprivate details",
		"wrong footer":           strings.Replace(plain, "END PGP PUBLIC KEY", "END PGP PRIVATE KEY", 1),
		"secret armor":           recoveryTestArmor(t, openpgp.PrivateKeyType, secret.Bytes(), nil),
		"secret in public armor": recoveryTestArmor(t, openpgp.PublicKeyType, secret.Bytes(), nil),
		"secret subkey packet":   combine(subSecret.Bytes()),
		"marker packet":          combine([]byte{0xca, 3, 'P', 'G', 'P'}),
		"truncated packet":       combine([]byte{0xc2, 5, 4}),
		"oversize":               strings.Repeat("X", MaxRecoveryPublicKey+1),
		"empty":                  "",
	} {
		t.Run(name, func(t *testing.T) {
			key, fp, err := NormalizeRecoveryPublicKey(value)
			if key != "" || fp != "" || err != errRecoveryPublicKey {
				t.Fatalf("accepted malformed key or returned unsafe details: %v", err)
			}
		})
	}
}

func TestVerifyRecoverySignature(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		name := "v4"
		if v6 {
			name = "v6"
		}
		t.Run(name, func(t *testing.T) {
			cfg := recoveryTestConfig(recoveryTestTime, v6)
			entity := recoveryTestEntity(t, cfg)
			key := recoveryTestPublicKey(t, entity)
			signed := recoveryTestSign(t, entity.PrivateKey, recoveryTestChallenge, cfg)
			for _, envelope := range []string{signed, strings.ReplaceAll(signed, "\n", "\r\n"), strings.TrimSuffix(signed, "\n")} {
				if err := VerifyRecoverySignature(key, recoveryTestChallenge, envelope, recoveryTestTime); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRejectRecoverySignature(t *testing.T) {
	cfg := recoveryTestConfig(recoveryTestTime, false)
	entity := recoveryTestEntity(t, cfg)
	key := recoveryTestPublicKey(t, entity)
	otherKey := recoveryTestPublicKey(t, recoveryTestEntity(t, cfg))
	signed := recoveryTestSign(t, entity.PrivateKey, recoveryTestChallenge, cfg)
	block, _ := clearsign.Decode([]byte(signed))
	raw, err := io.ReadAll(block.ArmoredSignature.Body)
	if err != nil {
		t.Fatal(err)
	}
	header := signed[:strings.Index(signed, recoverySignatureMarker)]
	withSignaturePacket := func(p []byte) string {
		return header + recoveryTestArmor(t, openpgp.SignatureType, p, nil)
	}
	withHash := func(hash crypto.Hash, sigType packet.SignatureType, replacement string) string {
		t.Helper()
		packetSig := &packet.Signature{
			Version: 4, SigType: sigType, PubKeyAlgo: entity.PrimaryKey.PubKeyAlgo,
			Hash: hash, CreationTime: recoveryTestTime, IssuerKeyId: &entity.PrimaryKey.KeyId,
		}
		h, err := packetSig.PrepareSign(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = h.Write(block.Bytes); err != nil {
			t.Fatal(err)
		}
		// Disable the library's default salt notation for the deliberately
		// legacy SHA-1 fixture; its salt API is for modern hashes only.
		legacyCfg := *cfg
		useSalt := false
		legacyCfg.NonDeterministicSignaturesViaNotation = &useSalt
		if err = packetSig.Sign(h, entity.PrivateKey, &legacyCfg); err != nil {
			t.Fatal(err)
		}
		var wire bytes.Buffer
		if err = packetSig.Serialize(&wire); err != nil {
			t.Fatal(err)
		}
		return strings.Replace(withSignaturePacket(wire.Bytes()), "Hash: SHA256", "Hash: "+replacement, 1)
	}
	var withExtraBody bytes.Buffer
	opaque, err := packet.NewOpaqueReader(bytes.NewReader(raw)).Next()
	if err != nil {
		t.Fatal(err)
	}
	opaque.Contents = append(opaque.Contents, 0)
	if err = opaque.Serialize(&withExtraBody); err != nil {
		t.Fatal(err)
	}

	for name, value := range map[string]string{
		"extra signature packet":   withSignaturePacket(append(bytes.Clone(raw), raw...)),
		"junk after signature":     withSignaturePacket(append(bytes.Clone(raw), 1)),
		"junk in signature packet": withSignaturePacket(withExtraBody.Bytes()),
		"large v6 length":          withSignaturePacket([]byte{0xc2, 8, 6, 1, 27, 8, 0xff, 0xff, 0xff, 0xff}),
		"weak hash":                withHash(crypto.SHA1, packet.SigTypeText, "SHA1"),
		"binary signature type":    withHash(crypto.SHA256, packet.SigTypeBinary, "SHA256"),
		"incorrect hash header":    strings.Replace(signed, "Hash: SHA256", "Hash: SHA512", 1),
		"prefix junk":              "unknown prefix\n" + signed,
		"suffix junk":              signed + "\nunknown suffix",
		"two signed envelopes":     signed + "\n" + signed,
		"tampered cleartext":       strings.Replace(signed, "XYZ123", "XYZ124", 1),
		"extra cleartext":          strings.Replace(signed, "XYZ123\n", "XYZ123\n\n", 1),
		"trailing line space":      strings.Replace(signed, "XYZ123\n", "XYZ123 \n", 1),
		"missing dash escape":      strings.Replace(signed, "- - test", "- test", 1),
		"oversize":                 strings.Repeat("X", MaxRecoverySignedMessage+1),
	} {
		t.Run(name, func(t *testing.T) {
			if err := VerifyRecoverySignature(key, recoveryTestChallenge, value, recoveryTestTime); err != errRecoverySignature {
				t.Fatalf("accepted malformed signature or returned unsafe details: %v", err)
			}
		})
	}
	for _, challenge := range []string{"unexpected challenge", recoveryTestChallenge + "\n", "内容", ""} {
		if err := VerifyRecoverySignature(key, challenge, signed, recoveryTestTime); err != errRecoverySignature {
			t.Fatal("unexpected challenge was accepted")
		}
	}
	if err := VerifyRecoverySignature(otherKey, recoveryTestChallenge, signed, recoveryTestTime); err != errRecoverySignature {
		t.Fatal("signature made by an untrusted key was accepted")
	}
	if err := VerifyRecoverySignature(key, recoveryTestChallenge, signed, recoveryTestTime.Add(-time.Second)); err != errRecoverySignature {
		t.Fatal("future signature was accepted")
	}
	expiring := recoveryTestConfig(recoveryTestTime, false)
	expiring.SigLifetimeSecs = 10
	expired := recoveryTestSign(t, entity.PrivateKey, recoveryTestChallenge, expiring)
	if err := VerifyRecoverySignature(key, recoveryTestChallenge, expired, recoveryTestTime.Add(11*time.Second)); err != errRecoverySignature {
		t.Fatal("expired signature was accepted")
	}
}

func TestBoundedRecoveryCrossSignature(t *testing.T) {
	cfg := recoveryTestConfig(recoveryTestTime, false)
	entity := recoveryTestEntity(t, cfg)
	if err := entity.AddSigningSubkey(cfg); err != nil {
		t.Fatal(err)
	}
	embedded := entity.Subkeys[len(entity.Subkeys)-1].Bindings[0].Packet.EmbeddedSignature
	var serialized bytes.Buffer
	if err := embedded.Serialize(&serialized); err != nil {
		t.Fatal(err)
	}
	inner, err := packet.NewOpaqueReader(&serialized).Next()
	if err != nil {
		t.Fatal(err)
	}
	wrap := func(contents []byte) []byte {
		length := len(contents) + 1
		// Five-octet signature subpacket length; two-octet V4 list length.
		listLength := length + 5
		prefix := []byte{4, byte(packet.SigTypeSubkeyBinding), byte(packet.PubKeyAlgoEdDSA), 8,
			byte(listLength >> 8), byte(listLength), 0xff, 0, 0, byte(length >> 8), byte(length), 32}
		return append(append(prefix, contents...), 0, 0)
	}
	if !boundedRecoverySignature(wrap(inner.Contents), false) {
		t.Fatal("valid embedded signature rejected")
	}
	for _, malformed := range [][]byte{
		append(bytes.Clone(inner.Contents), 0), // trailing octet inside the cross-signature
		{6, byte(packet.SigTypePrimaryKeyBinding), byte(packet.PubKeyAlgoEd25519), 8, 0xff, 0xff, 0xff, 0xff},
		wrap(inner.Contents), // recursive embedded signature
	} {
		if boundedRecoverySignature(wrap(malformed), false) {
			t.Fatal("invalid embedded signature accepted")
		}
	}
	// A length-one subpacket includes only the type octet. Avoid passing this
	// malformed Exportable Certification to a library parser that indexes it.
	if boundedRecoverySignature([]byte{4, 1, 22, 8, 0, 2, 1, 4, 0, 0}, false) {
		t.Fatal("empty certification flag accepted")
	}
}

func FuzzRecoveryPacketParsing(f *testing.F) {
	f.Add([]byte{0xc2, 8, 6, 1, 27, 8, 0xff, 0xff, 0xff, 0xff})
	f.Add([]byte{0xc2, 10, 4, 1, 22, 8, 0, 2, 1, 4, 0, 0})
	f.Add([]byte{0xd1, 2, 1, 1})
	f.Add([]byte{0xcd, 4, 'a', '<', 'b', '>'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) <= MaxRecoveryPublicKey {
			readRecoveryPacket(raw)
		}
	})
}

func TestRecoverySigningKeyMustStillBeUsable(t *testing.T) {
	for _, subkey := range []bool{false, true} {
		name := "primary"
		if subkey {
			name = "signing subkey"
		}
		t.Run(name, func(t *testing.T) {
			created := recoveryTestConfig(recoveryTestTime, false)
			if !subkey {
				created.KeyLifetimeSecs = 60
			}
			entity := recoveryTestEntity(t, created)
			private := entity.PrivateKey
			if subkey {
				subCfg := recoveryTestConfig(recoveryTestTime, false)
				subCfg.KeyLifetimeSecs = 60
				if err := entity.AddSigningSubkey(subCfg); err != nil {
					t.Fatal(err)
				}
				private = entity.Subkeys[len(entity.Subkeys)-1].PrivateKey
			}
			key := recoveryTestPublicKey(t, entity)
			signed := recoveryTestSign(t, private, recoveryTestChallenge, recoveryTestConfig(recoveryTestTime.Add(time.Second), false))
			if err := VerifyRecoverySignature(key, recoveryTestChallenge, signed, recoveryTestTime.Add(10*time.Second)); err != nil {
				t.Fatal(err)
			}
			if err := VerifyRecoverySignature(key, recoveryTestChallenge, signed, recoveryTestTime.Add(61*time.Second)); err != errRecoverySignature {
				t.Fatal("signature from now-expired key was accepted")
			}
			revoked := recoveryTestConfig(recoveryTestTime.Add(20*time.Second), false)
			var err error
			if subkey {
				err = entity.Subkeys[len(entity.Subkeys)-1].Revoke(packet.KeySuperseded, "", revoked)
			} else {
				err = entity.Revoke(packet.KeySuperseded, "", revoked)
			}
			if err != nil {
				t.Fatal(err)
			}
			key = recoveryTestPublicKey(t, entity)
			if _, _, err := NormalizeRecoveryPublicKey(key); err != nil {
				t.Fatal("stored certificate should still be structurally readable")
			}
			if err := VerifyRecoverySignature(key, recoveryTestChallenge, signed, recoveryTestTime.Add(30*time.Second)); err != errRecoverySignature {
				t.Fatal("signature from now-revoked key was accepted")
			}
		})
	}
}

func TestRecoveryGPGInteroperability(t *testing.T) {
	gpg, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg unavailable")
	}
	home := t.TempDir()
	if gpgconf, err := exec.LookPath("gpgconf"); err == nil {
		t.Cleanup(func() { _ = exec.Command(gpgconf, "--homedir", home, "--kill", "gpg-agent").Run() })
	}
	run := func(input string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), gpg, append([]string{
			"--no-options", "--homedir", home, "--batch", "--no-tty", "--pinentry-mode", "loopback", "--passphrase", "",
		}, args...)...)
		cmd.Stdin = strings.NewReader(input)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("gpg %v: %v: %s", args, err, stderr.String())
		}
		return string(out)
	}
	const id = "Recovery Interop <recovery@example.test>"
	run("", "--quick-generate-key", id, "ed25519", "cert", "0")
	original := run("", "--armor", "--export", id)
	_, fingerprint, err := NormalizeRecoveryPublicKey(original)
	if err != nil || len(fingerprint) != 40 {
		t.Fatalf("normalize GPG public key: %v", err)
	}
	run("", "--quick-add-key", fingerprint, "ed25519", "sign", "0")
	armored := run("", "--armor", "--export", fingerprint)
	key, fp, err := NormalizeRecoveryPublicKey(armored)
	if err != nil || fp != fingerprint {
		t.Fatalf("normalize GPG public key with signing subkey: %v", err)
	}
	for _, stdin := range []string{recoveryTestChallenge, recoveryTestChallenge + "\n"} {
		signed := run(stdin, "--local-user", fingerprint, "--digest-algo", "SHA512", "--clearsign", "--output", "-")
		if err := VerifyRecoverySignature(key, recoveryTestChallenge, signed, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}
