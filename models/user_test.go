package models

import (
	"testing"
	"time"

	"github.com/opentreehole/go-common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseJWT(t *testing.T) {
	var user User
	jwt := "Bearer eyJ0eXAiOiJKV1QiLCJhbGciOiJIUzI1NiJ9.eyJ1aWQiOjE2LCJpc3MiOiJEU2lSa2NvWDJZV3dta3VqM3FFdFVxSE1uUnNvMjZQYiIsImlhdCI6MTY2MjUyNzg5OSwiaWQiOjE2LCJpc19hZG1pbiI6ZmFsc2UsIm5pY2tuYW1lIjoidXNlciIsIm9mZmVuc2VfY291bnQiOjAsInJvbGVzIjpbXSwidHlwZSI6ImFjY2VzcyIsImV4cCI6MTY2MjUyOTY5OX0.Ov_8cJay-Ta0jsPYUx1D-XDc_D1WK1iTdjnuEKAelaM"
	err := common.ParseJWTToken(jwt, &user)
	assert.Nilf(t, err, "ParseJWTToken failed: %v", err)
}

func TestMySQLBanDivisionRoundTrip(t *testing.T) {
	db := newMySQLTestDB(t)
	user := User{ID: 1}
	require.NoError(t, db.Create(&user).Error)

	// Five full-precision timestamps with a numeric offset exceed VARCHAR(191).
	end := time.Date(2027, 1, 2, 3, 4, 5, 123456789, time.FixedZone("CST", 8*3600))
	user.BanDivision = map[int]*time.Time{1: &end, 2: &end, 3: &end, 4: &end, 5: &end}
	require.NoError(t, db.Select("BanDivision", "OffenceCount").Save(&user).Error)

	var saved User
	require.NoError(t, db.First(&saved, user.ID).Error)
	require.Len(t, saved.BanDivision, len(user.BanDivision))
	for id := range user.BanDivision {
		require.NotNil(t, saved.BanDivision[id])
		assert.True(t, saved.BanDivision[id].Equal(end))
	}
}
