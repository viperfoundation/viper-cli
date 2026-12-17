package main

// -login-email: sign in with an email code through Turnkey, as the iOS app's "Continue with Email"
// (viper-apple Viper/Turnkey/EmailLogin.swift on TurnkeySwift v5.0.0):
//  1. Email OTP through Turnkey's Auth Proxy (https://docs.turnkey.com/reference/auth-proxy): no API key here.
//     The code is HPKE-sealed to the enclave target Turnkey signed, with our one-run P-256 session key bound to it.
//  2. Login to the email's sub-organization, or sign up a new one; it holds one ed25519 TON account at
//     turnkeyTonPath, created on first login.
//  3. exportWalletAccount to a one-time P-256 key. The bundle must be signed by Turnkey's pinned production
//     signer and name this sub-organization, then it is opened here (HPKE P-256/HKDF-SHA256/AES-256-GCM, info
//     "turnkey_hpke", aad enc||receiver: https://docs.turnkey.com/security/enclave-secure-channels).
//  4. The 32-byte seed is used only if it gives the public key Turnkey reported for the account; it then becomes
//     the identity exactly as -import does (importedKey -> startVault).
// Requests to api.turnkey.com carry an X-Stamp (https://docs.turnkey.com/developer-reference/api-overview/stamps).
// The session key lives only in memory and is dropped at the end, as the app's clearSession. Nothing prints the key.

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
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	turnkeyOrg         = "6aa382cb-af20-42b5-a2c6-e58815c470b3" // parent organization (public ID, as ViperTurnkeyConfig.swift)
	turnkeyProxyConfig = "d8040c15-b377-4ece-8ec3-e787c2ab2226" // Auth Proxy config (public ID)
	turnkeyTonPath     = "m/44'/607'/0'/0/0"                    // the app's EmailLoginCore.tonPath: changing it changes every account
	// Turnkey's pinned production keys (TurnkeySwift TurnkeyCrypto/Models/Constants.swift; the export signer is
	// also go-sdk encryptionkey.SignerProductionPublicKey).
	turnkeySigner    = "04cf288fe433cc4e1aa0ce1632feac4ea26bf2f5a09dcfe5a42c398e06898710330f0572882f4dbdf0f5304b8fc8703acd69adca9a4bbf7f5d00d20a5e364b2569"
	turnkeyOtpSigner = "046b4f88421f76b6ba418afc2ea1d8ced671337d7db6b80478a60d8531bf8f17fa9a512f0fef96fc0c9b4cd9dff70b34992e520ce04c79d931f6ff6296b547d201"
	turnkeyHpkeInfo  = "turnkey_hpke"
)

type turnkey struct {
	api, proxy        string // https://api.turnkey.com, https://authproxy.turnkey.com
	signer, otpSigner string // pinned enclave keys (tests use their own)
	poll              time.Duration
	hc                *http.Client
	session           *ecdsa.PrivateKey // this run's session key, memory only
	sessionPub        string            // its compressed public key, hex
	org               string            // the user's sub-organization
}

func newTurnkey() *turnkey {
	return &turnkey{api: "https://api.turnkey.com", proxy: "https://authproxy.turnkey.com",
		signer: turnkeySigner, otpSigner: turnkeyOtpSigner, poll: time.Second, hc: &http.Client{Timeout: 30 * time.Second}}
}

// loginEmail asks the email and the code, and returns the account's ed25519 key (checked against its public key).
// askLoginEmail is -login-email: the same precondition and hand-off as askImport; prints only public values.
func askLoginEmail(ask asker, out io.Writer) error {
	if err := noIdentity("-login-email"); err != nil {
		return err
	}
	k, addr, err := loginEmail(newTurnkey(), ask, out)
	if err != nil {
		return err
	}
	importedKey = k
	fmt.Fprintln(out, tag("ok")+" signed in by email; public key "+hex.EncodeToString(k.Public().(ed25519.PublicKey))+", TON address "+addr)
	return nil
}

// lineAsker reads a visible line (byte by byte, so nothing is buffered away from the password prompt after it).
func lineAsker(in io.Reader, out io.Writer) asker {
	return func(prompt string) (string, error) {
		fmt.Fprint(out, prompt)
		var b []byte
		one := make([]byte, 1)
		for {
			n, err := in.Read(one)
			if n == 1 && one[0] == '\n' {
				break
			}
			b = append(b, one[:n]...)
			if err == io.EOF && len(b) > 0 {
				break
			}
			if err != nil {
				return "", err
			}
		}
		return strings.TrimSpace(string(b)), nil
	}
}

func loginEmail(t *turnkey, ask asker, out io.Writer) (ed25519.PrivateKey, string, error) {
	e, err := ask("Email: ")
	if err != nil {
		return nil, "", err
	}
	email := strings.ToLower(strings.TrimSpace(e))
	if !plausibleEmail(email) {
		return nil, "", errors.New("enter a valid email address")
	}
	var otp struct{ OtpId, OtpEncryptionTargetBundle string }
	if err := t.call(t.proxy+"/v1/otp_init_v2", map[string]string{"contact": email, "otpType": "OTP_TYPE_EMAIL"}, &otp); err != nil {
		return nil, "", fmt.Errorf("could not send the code: %w", err)
	}
	fmt.Fprintln(out, tag("info")+" a code was sent to "+email)
	code, err := ask("Code from the email: ")
	if err != nil {
		return nil, "", err
	}

	if t.session, err = ecdsa.GenerateKey(elliptic.P256(), rand.Reader); err != nil {
		return nil, "", err
	}
	defer func() { t.session, t.sessionPub, t.org = nil, "", "" }() // the session ends with this run
	u, _ := t.session.PublicKey.Bytes()
	t.sessionPub = hex.EncodeToString(append([]byte{2 | u[64]&1}, u[1:33]...))

	sealed, err := sealOtp(otp.OtpEncryptionTargetBundle, t.otpSigner, strings.TrimSpace(code), t.sessionPub)
	if err != nil {
		return nil, "", err
	}
	var v struct{ VerificationToken string }
	if err := t.call(t.proxy+"/v1/otp_verify_v2", map[string]string{"encryptedOtpBundle": sealed, "otpId": otp.OtpId}, &v); err != nil {
		return nil, "", fmt.Errorf("the code is wrong or has expired: %w", err)
	}
	var tok struct {
		ID  string `json:"id"`
		Pub string `json:"public_key"`
	}
	if err := jwtClaims(v.VerificationToken, &tok); err != nil || tok.Pub != t.sessionPub {
		return nil, "", errors.New("turnkey: the verification token is not bound to this session key")
	}

	var acc struct{ OrganizationId string }
	if err := t.call(t.proxy+"/v1/account", map[string]string{"filterType": "EMAIL", "filterValue": email, "verificationToken": v.VerificationToken}, &acc); err != nil {
		return nil, "", err
	}
	if acc.OrganizationId == "" {
		if err := t.signup(email, tok.ID, v.VerificationToken); err != nil {
			return nil, "", err
		}
	}
	if err := t.login(tok.ID, v.VerificationToken); err != nil {
		return nil, "", err
	}

	addr, pub, err := t.tonAccount()
	if err != nil {
		return nil, "", err
	}
	target, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", err
	}
	res, err := t.activity("/public/v1/submit/export_wallet_account", "ACTIVITY_TYPE_EXPORT_WALLET_ACCOUNT",
		map[string]string{"address": addr, "targetPublicKey": hex.EncodeToString(target.PublicKey().Bytes())}, "exportWalletAccountResult")
	if err != nil {
		return nil, "", err
	}
	var exp struct{ ExportBundle string }
	if err := json.Unmarshal(res, &exp); err != nil {
		return nil, "", err
	}
	seed, err := decryptExport(exp.ExportBundle, t.signer, t.org, target)
	if err != nil {
		return nil, "", errors.New("the account key failed its check and was not used: " + err.Error())
	}
	defer clear(seed)
	k, err := accountKey(seed, pub)
	return k, addr, err
}

// accountKey: the exported seed becomes the identity only if it derives the public key Turnkey reported.
func accountKey(seed []byte, wantPub string) (ed25519.PrivateKey, error) {
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("the account key failed its check and was not used: not a 32-byte ed25519 seed")
	}
	k := ed25519.NewKeyFromSeed(seed)
	if hex.EncodeToString(k.Public().(ed25519.PublicKey)) != strings.ToLower(wantPub) {
		clear(k)
		return nil, errors.New("the account key failed its check and was not used: it does not match the account's public key")
	}
	return k, nil
}

func plausibleEmail(s string) bool {
	user, host, ok := strings.Cut(s, "@")
	return ok && user != "" && strings.Contains(host, ".") && !strings.Contains(host, "@") &&
		!strings.HasPrefix(host, ".") && !strings.HasSuffix(host, ".") && !strings.ContainsAny(s, " \t")
}

// ---- enclave bundles ----

// signedData checks a bundle's enclave signature against the pinned key and returns the signed data.
func signedData(bundle, signer string) ([]byte, error) {
	var b struct{ Data, DataSignature, EnclaveQuorumPublic string }
	if err := json.Unmarshal([]byte(bundle), &b); err != nil {
		return nil, errors.New("turnkey: bad bundle")
	}
	if b.EnclaveQuorumPublic != signer {
		return nil, errors.New("turnkey: bundle not signed by Turnkey's enclave")
	}
	pk, _ := hex.DecodeString(signer)
	key, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pk)
	if err != nil {
		return nil, err
	}
	data, err1 := hex.DecodeString(b.Data)
	sig, err2 := hex.DecodeString(b.DataSignature)
	h := sha256.Sum256(data)
	if err1 != nil || err2 != nil || !ecdsa.VerifyASN1(key, h[:], sig) {
		return nil, errors.New("turnkey: bad enclave signature")
	}
	return data, nil
}

func hpkeSuite() (hpke.KDF, hpke.AEAD, []byte) {
	return hpke.HKDFSHA256(), hpke.AES256GCM(), []byte(turnkeyHpkeInfo)
}

// decryptExport opens an export bundle made for target, after the signer and organization checks.
func decryptExport(bundle, signer, org string, target *ecdh.PrivateKey) ([]byte, error) {
	data, err := signedData(bundle, signer)
	if err != nil {
		return nil, err
	}
	var in struct{ EncappedPublic, Ciphertext, OrganizationId string }
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, errors.New("turnkey: bad export data")
	}
	if in.OrganizationId != org {
		return nil, errors.New("turnkey: export bundle is for another organization")
	}
	enc, err1 := hex.DecodeString(in.EncappedPublic)
	ct, err2 := hex.DecodeString(in.Ciphertext)
	if err1 != nil || err2 != nil {
		return nil, errors.New("turnkey: bad export data")
	}
	k, err := hpke.NewDHKEMPrivateKey(target)
	if err != nil {
		return nil, err
	}
	kdf, aead, info := hpkeSuite()
	r, err := hpke.NewRecipient(enc, k, kdf, aead, info)
	if err != nil {
		return nil, err
	}
	return r.Open(slices.Concat(enc, target.PublicKey().Bytes()), ct)
}

// sealOtp encrypts the code and the session public key to the OTP target Turnkey signed
// (TurnkeySwift HpkeHelpers.encryptOtpCodeToBundle).
func sealOtp(targetBundle, signer, code, pub string) (string, error) {
	data, err := signedData(targetBundle, signer)
	if err != nil {
		return "", err
	}
	var in struct{ TargetPublic string }
	if err := json.Unmarshal(data, &in); err != nil {
		return "", errors.New("turnkey: bad OTP target")
	}
	tp, err := hex.DecodeString(in.TargetPublic)
	if err != nil {
		return "", errors.New("turnkey: bad OTP target key")
	}
	pk, err := ecdh.P256().NewPublicKey(tp)
	if err != nil {
		return "", errors.New("turnkey: bad OTP target key")
	}
	hpk, err := hpke.NewDHKEMPublicKey(pk)
	if err != nil {
		return "", err
	}
	kdf, aead, info := hpkeSuite()
	enc, s, err := hpke.NewSender(hpk, kdf, aead, info)
	if err != nil {
		return "", err
	}
	pt, _ := json.Marshal(map[string]string{"otp_code": code, "public_key": pub}) // sorted keys, as the app
	ct, err := s.Seal(slices.Concat(enc, tp), pt)
	if err != nil {
		return "", err
	}
	out, _ := json.Marshal(map[string]string{"encappedPublic": hex.EncodeToString(enc), "ciphertext": hex.EncodeToString(ct)})
	return string(out), nil
}

// jwtClaims reads a JWT's payload. Not a trust decision: the server checks the token; we only take ids from it.
func jwtClaims(jwt string, v any) error {
	p := strings.Split(jwt, ".")
	if len(p) != 3 {
		return errors.New("not a JWT")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(p[1], "="))
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// ---- auth proxy: login / signup with a client signature over the token usage ----

type tokenUsage struct {
	Login *struct {
		PublicKey string `json:"publicKey"`
	} `json:"login,omitempty"`
	SignupV2 *signupUsage `json:"signupV2,omitempty"`
	TokenID  string       `json:"tokenId"`
	Type     string       `json:"type"`
}

type signupUsage struct {
	ApiKeys        []any  `json:"apiKeys"`
	Authenticators []any  `json:"authenticators"`
	Email          string `json:"email"`
	OauthProviders []any  `json:"oauthProviders"`
}

func (t *turnkey) clientSignature(u tokenUsage) (map[string]string, error) {
	msg, _ := json.Marshal(u)
	h := sha256.Sum256(msg)
	r, s, err := ecdsa.Sign(rand.Reader, t.session, h[:])
	if err != nil {
		return nil, err
	}
	sig := append(r.FillBytes(make([]byte, 32)), s.FillBytes(make([]byte, 32))...) // raw r||s, as the app
	return map[string]string{"message": string(msg), "publicKey": t.sessionPub,
		"scheme": "CLIENT_SIGNATURE_SCHEME_API_P256", "signature": hex.EncodeToString(sig)}, nil
}

func (t *turnkey) signup(email, tokenID, token string) error {
	none := []any{}
	cs, err := t.clientSignature(tokenUsage{SignupV2: &signupUsage{none, none, email, none}, TokenID: tokenID, Type: "USAGE_TYPE_SIGNUP"})
	if err != nil {
		return err
	}
	return t.call(t.proxy+"/v1/signup_v2", map[string]any{"apiKeys": none, "authenticators": none, "oauthProviders": none,
		"clientSignature": cs, "organizationName": "sub-org-" + strconv.FormatInt(time.Now().Unix(), 10),
		"userEmail": email, "userName": email, "verificationToken": token}, &struct{}{})
}

func (t *turnkey) login(tokenID, token string) error {
	cs, err := t.clientSignature(tokenUsage{Login: &struct {
		PublicKey string `json:"publicKey"`
	}{t.sessionPub}, TokenID: tokenID, Type: "USAGE_TYPE_LOGIN"})
	if err != nil {
		return err
	}
	var r struct{ Session string }
	if err := t.call(t.proxy+"/v1/otp_login_v2", map[string]any{"clientSignature": cs, "invalidateExisting": false,
		"publicKey": t.sessionPub, "verificationToken": token}, &r); err != nil {
		return err
	}
	var c struct {
		Org string `json:"organization_id"`
		Pub string `json:"public_key"`
	}
	if err := jwtClaims(r.Session, &c); err != nil || c.Org == "" || c.Pub != t.sessionPub {
		return errors.New("turnkey: the session is not for this session key")
	}
	t.org = c.Org
	return nil
}

// ---- api.turnkey.com: stamped queries and activities ----

// tonAccount finds the sub-organization's ed25519 TON account, creating its wallet on first login.
func (t *turnkey) tonAccount() (addr, pub string, err error) {
	find := func() (bool, error) {
		var r struct {
			Accounts []struct{ Address, Curve, Path, PublicKey string }
		}
		if err := t.call(t.api+"/public/v1/query/list_wallet_accounts", map[string]string{"organizationId": t.org}, &r); err != nil {
			return false, err
		}
		for _, a := range r.Accounts {
			if a.Curve == "CURVE_ED25519" && a.Path == turnkeyTonPath && a.PublicKey != "" {
				addr, pub = a.Address, a.PublicKey
				return true, nil
			}
		}
		return false, nil
	}
	if ok, err := find(); ok || err != nil {
		return addr, pub, err
	}
	if _, err := t.activity("/public/v1/submit/create_wallet", "ACTIVITY_TYPE_CREATE_WALLET", map[string]any{
		"accounts": []map[string]string{{"addressFormat": "ADDRESS_FORMAT_TON_V5R1", "curve": "CURVE_ED25519",
			"path": turnkeyTonPath, "pathFormat": "PATH_FORMAT_BIP32"}},
		"walletName": "Viper"}, "createWalletResult"); err != nil {
		return "", "", err
	}
	if ok, err := find(); !ok || err != nil {
		return "", "", errors.Join(errors.New("turnkey: no TON account after creating the wallet"), err)
	}
	return addr, pub, nil
}

func (t *turnkey) activity(path, typ string, params any, resultKey string) (json.RawMessage, error) {
	var r struct {
		Activity struct {
			ID, Status string
			Result     map[string]json.RawMessage
		}
	}
	err := t.call(t.api+path, map[string]any{"type": typ, "timestampMs": strconv.FormatInt(time.Now().UnixMilli(), 10),
		"organizationId": t.org, "parameters": params}, &r)
	for i := 0; err == nil && (r.Activity.Status == "ACTIVITY_STATUS_CREATED" || r.Activity.Status == "ACTIVITY_STATUS_PENDING") && i < 60; i++ {
		time.Sleep(t.poll)
		err = t.call(t.api+"/public/v1/query/get_activity", map[string]string{"organizationId": t.org, "activityId": r.Activity.ID}, &r)
	}
	if err != nil {
		return nil, err
	}
	if res := r.Activity.Result[resultKey]; r.Activity.Status == "ACTIVITY_STATUS_COMPLETED" && res != nil {
		return res, nil
	}
	return nil, fmt.Errorf("turnkey %s: %s", typ, r.Activity.Status)
}

// call POSTs JSON: to the auth proxy with its config id, to the API stamped with the session key.
func (t *turnkey) call(url string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.HasPrefix(url, t.proxy+"/") {
		req.Header.Set("X-Auth-Proxy-Config-ID", turnkeyProxyConfig)
	} else {
		h := sha256.Sum256(b)
		sig, err := ecdsa.SignASN1(rand.Reader, t.session, h[:])
		if err != nil {
			return err
		}
		st, _ := json.Marshal(map[string]string{"publicKey": t.sessionPub, "scheme": "SIGNATURE_SCHEME_TK_API_P256", "signature": hex.EncodeToString(sig)})
		req.Header.Set("X-Stamp", base64.RawURLEncoding.EncodeToString(st))
	}
	resp, err := t.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct{ Message string }
		if json.Unmarshal(data, &e) != nil || e.Message == "" {
			e.Message = resp.Status
		}
		return fmt.Errorf("turnkey %s: %s", url[strings.LastIndex(url, "/")+1:], e.Message)
	}
	return json.Unmarshal(data, out)
}
