package appref

// Exported handles on the verbatim app functions for the compatibility tests (not part of the copied block).

func Seal(mode string, priv, peerPub [32]byte, plaintext []byte) (nonce, ct []byte, err error) {
	switch mode {
	case "v1":
		return encryptMessageV1(priv, peerPub, plaintext)
	case "v2":
		return encryptMessageV2(priv, peerPub, plaintext)
	case "v3":
		return encryptMessageV3(priv, peerPub, plaintext)
	}
	panic("appref: unknown mode " + mode)
}

func Open(priv, peerPub [32]byte, nonce, ct []byte) ([]byte, error) {
	return decryptMessage(priv, peerPub, nonce, ct)
}
