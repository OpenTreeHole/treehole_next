package tests

import (
	"testing"

	. "treehole_next/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/exp/slices"
)

// Favorite mutations must not change the fixtures used by other API tests.
func isolateFavorites(t *testing.T) {
	t.Helper()
	original := DB
	tx := original.Begin()
	require.NoError(t, tx.Error)
	DB = tx
	t.Cleanup(func() {
		DB = original
		require.NoError(t, tx.Rollback().Error)
	})
}

func TestListFavorites(t *testing.T) {
	var holes Holes
	testAPIModel(t, "get", "/api/user/favorites", 200, &holes)
	assert.EqualValues(t, 10, len(holes))
}

func TestAddFavorite(t *testing.T) {
	isolateFavorites(t)
	data := Map{"hole_id": 11}
	testAPI(t, "post", "/api/user/favorites", 201, data)
	testAPI(t, "post", "/api/user/favorites", 201, data) // duplicated, refresh updated_at
}

func TestModifyFavorites(t *testing.T) {
	isolateFavorites(t)
	data := Map{"hole_ids": []int{1, 2, 5, 6, 7}}
	testAPI(t, "put", "/api/user/favorites", 201, data)
	testAPI(t, "put", "/api/user/favorites", 201, data) // duplicated
	var userFavorites []UserFavorite
	DB.Where("user_id = ?", 1).Find(&userFavorites)
	assert.EqualValues(t, 5, len(userFavorites))
}

func TestDeleteFavorite(t *testing.T) {
	isolateFavorites(t)
	data := Map{"hole_id": 1}
	testAPI(t, "delete", "/api/user/favorites", 200, data)
	var userFavorites []UserFavorite
	DB.Where("user_id = ?", 1).Find(&userFavorites)
	assert.EqualValues(t, false, slices.Contains(userFavorites, UserFavorite{UserID: 1, HoleID: 1}))
	favouriteLen := len(userFavorites)

	testAPI(t, "delete", "/api/user/favorites", 200, data) // duplicated
	DB.Where("user_id = ?", 1).Find(&userFavorites)
	assert.EqualValues(t, favouriteLen, len(userFavorites))
}
