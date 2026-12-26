package app

import (
	"crypto/rand"
	"math/big"

	"github.com/anbarsaleem/jellyttl/internal/core"
)

// Lowercase letters only, so that a TV remote never has to change keyboards.
// Left out are i, l, o, q and v, and m, which looks like rn.
const passwordLetters = "abcdefghjknprstuwxyz"

// 22 of 20 letters are 95.08 bits.
const passwordLength = 22

func newPassword() (core.Secret, error) {
	b := make([]byte, passwordLength)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(passwordLetters))))
		if err != nil {
			return core.Secret{}, err
		}
		b[i] = passwordLetters[n.Int64()]
	}
	return core.NewSecret(string(b)), nil
}
