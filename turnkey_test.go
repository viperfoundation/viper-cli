package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// A real export bundle signed by Turnkey's production signer, with its target key and organization
// (TurnkeySwift v5.0.0 Tests/TurnkeyCryptoTests.swift testDecryptExportBundleMnemonic). The target key is a
// published test value, not a secret.
const (
	fixtureBundle = `{"version":"v1.0.0","data":"7b22656e6361707065645075626c6963223a2230343434313065633837653566653266666461313561313866613337376132316133633431633334373666383631333362343238306164373631303266343064356462326463353362343730303763636139336166666330613535316464353134333937643039373931636664393233306663613330343862313731663364363738222c2263697068657274657874223a22656662303538626633666634626534653232323330326266326636303738363062343237346232623031616339343536643362613638646135613235363236303030613839383262313465306261663061306465323966353434353461333739613362653664633364386339343938376131353638633764393566396663346239316265663232316165356562383432333361323833323131346431373962646664636631643066376164656231353766343131613439383430222c226f7267616e697a6174696f6e4964223a2266396133316336342d643630342d343265342d396265662d613737333039366166616437227d","dataSignature":"304502203a7dc258590a637e76f6be6ed1a2080eed5614175060b9073f5e36592bdaf610022100ab9955b603df6cf45408067f652da48551652451b91967bf37dd094d13a7bdd4","enclaveQuorumPublic":"04cf288fe433cc4e1aa0ce1632feac4ea26bf2f5a09dcfe5a42c398e06898710330f0572882f4dbdf0f5304b8fc8703acd69adca9a4bbf7f5d00d20a5e364b2569"}`
	fixtureTarget = "ffc6090f14bcf260e5dfe63f45412e60a477bb905956d7cc90195b71c2a544b3"
	fixtureOrg    = "f9a31c64-d604-42e4-9bef-a773096afad7"
	fixturePlain  = "leaf lady until indicate praise final route toast cake minimum insect unknown"
)

func fixtureKey(t *testing.T) *ecdh.PrivateKey {
	b, _ := hex.DecodeString(fixtureTarget)
	k, err := ecdh.P256().NewPrivateKey(b)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// The real bundle opens under the pinned signer and its organization, and is refused otherwise.
func TestTurnkeyDecryptFixtureBundle(t *testing.T) {
	got, err := decryptExport(fixtureBundle, turnkeySigner, fixtureOrg, fixtureKey(t))
	if err != nil || string(got) != fixturePlain {
		t.Fatalf("fixture: %q %v", got, err)
	}
	other, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ob, _ := other.PublicKey.Bytes()
	if _, err := decryptExport(fixtureBundle, hex.EncodeToString(ob), fixtureOrg, fixtureKey(t)); err == nil {
		t.Fatal("wrong pinned signer accepted")
	}
	if _, err := decryptExport(fixtureBundle, turnkeySigner, turnkeyOrg, fixtureKey(t)); err == nil || !strings.Contains(err.Error(), "another organization") {
		t.Fatalf("wrong organization accepted: %v", err)
	}
	tampered := strings.Replace(fixtureBundle, `"data":"7b22`, `"data":"7b20`, 1)
	if _, err := decryptExport(tampered, turnkeySigner, fixtureOrg, fixtureKey(t)); err == nil {
		t.Fatal("tampered data accepted")
	}
	// A bundle signed by an attacker's own key that names itself as the signer.
	if _, err := decryptExport(signBundle(t, other, map[string]string{"organizationId": fixtureOrg}), turnkeySigner, fixtureOrg, fixtureKey(t)); err == nil {
		t.Fatal("self-signed bundle accepted")
	}
	if _, err := decryptExport(fixtureBundle, turnkeySigner, fixtureOrg, mustECDH(t)); err == nil {
		t.Fatal("opened with the wrong target key")
	}
}

// The seed is the app's Account Key: ed25519 RFC 8032 (CryptoKit Curve25519.Signing in EmailLoginCore.accountKey),
// the same identity -import gives for that hex.
func TestTurnkeySeedIsTheAppsAccountKey(t *testing.T) {
	seed, _ := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60") // RFC 8032 7.1 test 1
	pub := "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
	k, err := accountKey(seed, strings.ToUpper(pub))
	if err != nil {
		t.Fatal(err)
	}
	imp, err := parseImport(hex.EncodeToString(seed))
	if err != nil || !k.Equal(imp) {
		t.Fatalf("not the -import identity: %v", err)
	}
	other := "3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c"
	if _, err := accountKey(seed, other); err == nil {
		t.Fatal("mismatched public key accepted")
	}
	if _, err := accountKey(seed[:31], pub); err == nil {
		t.Fatal("short seed accepted")
	}
}

// ---- a fake Turnkey for the whole flow ----

func mustECDH(t *testing.T) *ecdh.PrivateKey {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func signBundle(t *testing.T, signer *ecdsa.PrivateKey, inner any) string {
	data, _ := json.Marshal(inner)
	h := sha256.Sum256(data)
	sig, err := ecdsa.SignASN1(rand.Reader, signer, h[:])
	if err != nil {
		t.Fatal(err)
	}
	pub, _ := signer.PublicKey.Bytes()
	b, _ := json.Marshal(map[string]string{"version": "v1.0.0", "data": hex.EncodeToString(data),
		"dataSignature": hex.EncodeToString(sig), "enclaveQuorumPublic": hex.EncodeToString(pub)})
	return string(b)
}

func jwtOf(claims any) string {
	b, _ := json.Marshal(claims)
	return "e30." + base64.RawURLEncoding.EncodeToString(b) + ".sig"
}

func compressedPub(t *testing.T, hexPub string) *ecdsa.PublicKey {
	b, _ := hex.DecodeString(hexPub)
	x, y := elliptic.UnmarshalCompressed(elliptic.P256(), b)
	if x == nil {
		t.Fatalf("bad compressed key %s", hexPub)
	}
	u := append([]byte{4}, append(x.FillBytes(make([]byte, 32)), y.FillBytes(make([]byte, 32))...)...)
	k, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), u)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// Signup (new email), login, wallet creation, a pending export and the checks, against a fake Turnkey that
// verifies what the real one does: proxy config header, sealed code, client signatures, X-Stamp.
func TestTurnkeyLoginEmailFlow(t *testing.T) {
	signer, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	otpSigner, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	otpKey := mustECDH(t)
	_, account, _ := ed25519.GenerateKey(nil)
	accountPub := hex.EncodeToString(account.Public().(ed25519.PublicKey))
	const sub, addr = "sub-org-1", "UQ-ton-address"
	var sessionPub, exportTarget string
	var walletMade, signedUp, polled bool

	fail := func(w http.ResponseWriter, msg string) {
		w.WriteHeader(400)
		json.NewEncoder(w).Encode(map[string]string{"message": msg})
	}
	verifyRaw := func(cs map[string]string) bool {
		sig, _ := hex.DecodeString(cs["signature"])
		h := sha256.Sum256([]byte(cs["message"]))
		return len(sig) == 64 && cs["publicKey"] == sessionPub &&
			ecdsa.Verify(compressedPub(t, sessionPub), h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:]))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw := new(bytes.Buffer)
		raw.ReadFrom(r.Body)
		json.Unmarshal(raw.Bytes(), &body)
		str := func(k string) string { s, _ := body[k].(string); return s }
		reply := func(v any) { json.NewEncoder(w).Encode(v) }
		path := strings.TrimPrefix(r.URL.Path, "/proxy") // the fake serves the proxy under /proxy
		if path != r.URL.Path {
			if r.Header.Get("X-Auth-Proxy-Config-ID") != turnkeyProxyConfig {
				fail(w, "no config id")
				return
			}
		} else {
			st, _ := base64.RawURLEncoding.DecodeString(r.Header.Get("X-Stamp"))
			var s map[string]string
			json.Unmarshal(st, &s)
			sig, _ := hex.DecodeString(s["signature"])
			h := sha256.Sum256(raw.Bytes())
			if s["publicKey"] != sessionPub || s["scheme"] != "SIGNATURE_SCHEME_TK_API_P256" || !ecdsa.VerifyASN1(compressedPub(t, sessionPub), h[:], sig) || str("organizationId") != sub {
				fail(w, "bad stamp")
				return
			}
		}
		switch path {
		case "/v1/otp_init_v2":
			if str("contact") != "me@example.com" || str("otpType") != "OTP_TYPE_EMAIL" {
				fail(w, "bad init")
				return
			}
			reply(map[string]string{"otpId": "otp1", "otpEncryptionTargetBundle": signBundle(t, otpSigner,
				map[string]string{"targetPublic": hex.EncodeToString(otpKey.PublicKey().Bytes())})})
		case "/v1/otp_verify_v2":
			var sealed map[string]string
			json.Unmarshal([]byte(str("encryptedOtpBundle")), &sealed)
			enc, _ := hex.DecodeString(sealed["encappedPublic"])
			ct, _ := hex.DecodeString(sealed["ciphertext"])
			k, _ := hpke.NewDHKEMPrivateKey(otpKey)
			rc, err := hpke.NewRecipient(enc, k, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("turnkey_hpke"))
			if err != nil {
				fail(w, err.Error())
				return
			}
			pt, err := rc.Open(slices.Concat(enc, otpKey.PublicKey().Bytes()), ct)
			var p map[string]string
			json.Unmarshal(pt, &p)
			if err != nil || p["otp_code"] != "123456" || str("otpId") != "otp1" {
				fail(w, "wrong code")
				return
			}
			sessionPub = p["public_key"]
			reply(map[string]string{"verificationToken": jwtOf(map[string]string{"id": "tok1", "public_key": sessionPub})})
		case "/v1/account":
			reply(map[string]string{"organizationId": map[bool]string{true: sub}[signedUp]})
		case "/v1/signup_v2":
			cs, _ := body["clientSignature"].(map[string]any)
			m := map[string]string{}
			for k, v := range cs {
				m[k], _ = v.(string)
			}
			if !verifyRaw(m) || !strings.Contains(m["message"], `"type":"USAGE_TYPE_SIGNUP"`) || !strings.Contains(m["message"], `"email":"me@example.com"`) || str("userEmail") != "me@example.com" {
				fail(w, "bad signup")
				return
			}
			signedUp = true
			reply(map[string]string{"organizationId": sub})
		case "/v1/otp_login_v2":
			cs, _ := body["clientSignature"].(map[string]any)
			m := map[string]string{}
			for k, v := range cs {
				m[k], _ = v.(string)
			}
			if !signedUp || !verifyRaw(m) || m["message"] != `{"login":{"publicKey":"`+sessionPub+`"},"tokenId":"tok1","type":"USAGE_TYPE_LOGIN"}` {
				fail(w, "bad login")
				return
			}
			reply(map[string]string{"session": jwtOf(map[string]string{"organization_id": sub, "public_key": sessionPub})})
		case "/public/v1/query/list_wallet_accounts":
			acc := []map[string]string{}
			if walletMade {
				acc = append(acc, map[string]string{"address": "0xother", "curve": "CURVE_SECP256K1", "path": turnkeyTonPath, "publicKey": "02aa"},
					map[string]string{"address": addr, "curve": "CURVE_ED25519", "path": turnkeyTonPath, "publicKey": accountPub})
			}
			reply(map[string]any{"accounts": acc})
		case "/public/v1/submit/create_wallet":
			if str("type") != "ACTIVITY_TYPE_CREATE_WALLET" || !strings.Contains(raw.String(), `"addressFormat":"ADDRESS_FORMAT_TON_V5R1"`) {
				fail(w, "bad create")
				return
			}
			walletMade = true
			reply(map[string]any{"activity": map[string]any{"id": "a1", "status": "ACTIVITY_STATUS_COMPLETED", "result": map[string]any{"createWalletResult": map[string]any{}}}})
		case "/public/v1/submit/export_wallet_account":
			p, _ := body["parameters"].(map[string]any)
			if p["address"] != addr {
				fail(w, "bad export")
				return
			}
			exportTarget, _ = p["targetPublicKey"].(string)
			reply(map[string]any{"activity": map[string]any{"id": "a2", "status": "ACTIVITY_STATUS_PENDING"}})
		case "/public/v1/query/get_activity":
			tp, _ := hex.DecodeString(exportTarget)
			pk, _ := ecdh.P256().NewPublicKey(tp)
			hk, _ := hpke.NewDHKEMPublicKey(pk)
			enc, s, _ := hpke.NewSender(hk, hpke.HKDFSHA256(), hpke.AES256GCM(), []byte("turnkey_hpke"))
			ct, _ := s.Seal(slices.Concat(enc, tp), account.Seed())
			polled = true
			reply(map[string]any{"activity": map[string]any{"id": "a2", "status": "ACTIVITY_STATUS_COMPLETED", "result": map[string]any{
				"exportWalletAccountResult": map[string]string{"address": addr, "exportBundle": signBundle(t, signer,
					map[string]string{"encappedPublic": hex.EncodeToString(enc), "ciphertext": hex.EncodeToString(ct), "organizationId": sub})}}}})
		default:
			fail(w, "unknown "+r.URL.Path)
		}
	}))
	defer srv.Close()

	tk := newTurnkey()
	tk.api, tk.proxy, tk.poll, tk.hc = srv.URL, srv.URL+"/proxy", 0, srv.Client()
	sb, _ := signer.PublicKey.Bytes()
	ob, _ := otpSigner.PublicKey.Bytes()
	tk.signer, tk.otpSigner = hex.EncodeToString(sb), hex.EncodeToString(ob)

	var out bytes.Buffer
	k, gotAddr, err := loginEmail(tk, answers(" Me@Example.com ", "123456"), &out)
	if err != nil {
		t.Fatal(err)
	}
	if !k.Equal(account) || gotAddr != addr || !polled {
		t.Fatalf("wrong account (addr %q, polled %v)", gotAddr, polled)
	}
	if strings.Contains(out.String(), hex.EncodeToString(account.Seed())) || tk.session != nil {
		t.Fatal("key printed or session kept")
	}

	// The same flow with the real pinned signer refuses the fake enclave's export.
	signedUp, walletMade, sessionPub = false, false, ""
	tk.signer = turnkeySigner
	if _, _, err := loginEmail(tk, answers("me@example.com", "123456"), &out); err == nil || !strings.Contains(err.Error(), "not used") {
		t.Fatalf("export from a non-Turnkey signer accepted: %v", err)
	}
	// A wrong code stops at verification.
	if _, _, err := loginEmail(tk, answers("me@example.com", "000000"), &out); err == nil || !strings.Contains(err.Error(), "wrong or has expired") {
		t.Fatalf("wrong code: %v", err)
	}
	if _, _, err := loginEmail(tk, answers("not-an-email", "1"), &out); err == nil {
		t.Fatal("bad email accepted")
	}
}

// -login-email saves the account exactly as -import does, and never touches a folder with an identity.
func TestLoginEmailNeedsAnEmptyFolder(t *testing.T) {
	vaultDir(t)
	pub, priv, _ := ed25519.GenerateKey(nil)
	if err := saveClientKeys(pub, priv); err != nil {
		t.Fatal(err)
	}
	if err := askLoginEmail(answers("me@example.com"), new(bytes.Buffer)); err == nil || !strings.Contains(err.Error(), "already has an identity") {
		t.Fatalf("must refuse: %v", err)
	}
}

func TestLineAsker(t *testing.T) {
	in := strings.NewReader(" me@example.com \r\n123456")
	a := lineAsker(in, new(bytes.Buffer))
	if s, err := a("Email: "); err != nil || s != "me@example.com" {
		t.Fatalf("%q %v", s, err)
	}
	if s, err := a("Code: "); err != nil || s != "123456" {
		t.Fatalf("%q %v", s, err)
	}
	if _, err := a("x"); err == nil {
		t.Fatal("EOF must be an error")
	}
}
