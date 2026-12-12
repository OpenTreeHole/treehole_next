package tests

import (
	"sync"
	"testing"
	"time"

	. "treehole_next/models"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/exp/slices"
	"gorm.io/gorm"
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
	hole := Hole{DivisionID: 1}
	require.NoError(t, DB.Create(&hole).Error)
	var groupBefore FavoriteGroup
	require.NoError(t, DB.Where("user_id = ? AND favorite_group_id = ?", 1, 0).Take(&groupBefore).Error)
	var holeBefore Hole
	require.NoError(t, DB.Take(&holeBefore, hole.ID).Error)

	data := Map{"hole_id": hole.ID}
	testAPI(t, "post", "/api/user/favorites", 201, data)

	oldCreatedAt := time.Unix(1, 0)
	require.NoError(t, DB.Model(&UserFavorite{}).
		Where("user_id = ? AND favorite_group_id = ? AND hole_id = ?", 1, 0, hole.ID).
		UpdateColumn("created_at", oldCreatedAt).Error)
	testAPI(t, "post", "/api/user/favorites", 201, data) // duplicated, refresh created_at

	var favorite UserFavorite
	require.NoError(t, DB.Where("user_id = ? AND favorite_group_id = ? AND hole_id = ?", 1, 0, hole.ID).Take(&favorite).Error)
	assert.True(t, favorite.CreatedAt.After(oldCreatedAt), "duplicate favorite should refresh created_at")

	var count int64
	require.NoError(t, DB.Model(&UserFavorite{}).
		Where("user_id = ? AND favorite_group_id = ? AND hole_id = ?", 1, 0, hole.ID).
		Count(&count).Error)
	assert.EqualValues(t, 1, count)

	var groupAfter FavoriteGroup
	require.NoError(t, DB.Where("user_id = ? AND favorite_group_id = ?", 1, 0).Take(&groupAfter).Error)
	assert.Equal(t, groupBefore.Count+1, groupAfter.Count)
	var holeAfter Hole
	require.NoError(t, DB.Take(&holeAfter, hole.ID).Error)
	assert.Equal(t, holeBefore.FavoriteCount+1, holeAfter.FavoriteCount)
}

func TestAddFavoriteConcurrentDuplicate(t *testing.T) {
	hole := Hole{DivisionID: 1}
	require.NoError(t, DB.Create(&hole).Error)

	var groupBefore FavoriteGroup
	require.NoError(t, DB.Where("user_id = ? AND favorite_group_id = ?", 1, 0).Take(&groupBefore).Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			return DeleteUserFavorite(tx, 1, hole.ID, 0)
		}))
		require.NoError(t, DB.Unscoped().Delete(&hole).Error)
	})

	const workers = 16
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- DB.Transaction(func(tx *gorm.DB) error {
				return AddUserFavorite(tx, 1, hole.ID, 0)
			})
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	var count int64
	require.NoError(t, DB.Model(&UserFavorite{}).
		Where("user_id = ? AND favorite_group_id = ? AND hole_id = ?", 1, 0, hole.ID).
		Count(&count).Error)
	assert.EqualValues(t, 1, count)

	var groupAfter FavoriteGroup
	require.NoError(t, DB.Where("user_id = ? AND favorite_group_id = ?", 1, 0).Take(&groupAfter).Error)
	assert.Equal(t, groupBefore.Count+1, groupAfter.Count)
	var holeAfter Hole
	require.NoError(t, DB.Take(&holeAfter, hole.ID).Error)
	assert.Equal(t, 1, holeAfter.FavoriteCount)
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

func TestFavoriteReplacementCounters(t *testing.T) {
	isolateFavorites(t)
	h1, h2 := Hole{DivisionID: 1}, Hole{DivisionID: 1}
	require.NoError(t, DB.Create(&h1).Error)
	require.NoError(t, DB.Create(&h2).Error)
	for _, id := range []int{h1.ID, h1.ID, h2.ID, h2.ID} {
		testAPI(t, "put", "/api/user/favorites", 201, Map{"hole_ids": []int{id}})
		for _, holeID := range []int{h1.ID, h2.ID} {
			var got Hole
			require.NoError(t, DB.First(&got, holeID).Error)
			expected := 0
			if id == holeID {
				expected = 1
			}
			require.Equal(t, expected, got.FavoriteCount)
		}
	}
}

func TestDuplicateSubscription(t *testing.T) {
	isolateFavorites(t)
	hole := Hole{DivisionID: 1}
	require.NoError(t, DB.Create(&hole).Error)
	data := Map{"hole_id": hole.ID}
	testAPI(t, "post", "/api/users/subscriptions", 201, data)
	old := time.Unix(1, 0)
	require.NoError(t, DB.Model(&UserSubscription{}).Where("hole_id = ?", hole.ID).UpdateColumn("created_at", old).Error)
	testAPI(t, "post", "/api/users/subscriptions", 201, data)
	var sub UserSubscription
	require.NoError(t, DB.Where("hole_id = ?", hole.ID).Take(&sub).Error)
	require.True(t, sub.CreatedAt.After(old))
	var got Hole
	require.NoError(t, DB.First(&got, hole.ID).Error)
	require.Equal(t, 1, got.SubscriptionCount)
	testAPI(t, "delete", "/api/users/subscriptions", 200, data)
	testAPI(t, "delete", "/api/users/subscription", 200, data)
	require.NoError(t, DB.First(&got, hole.ID).Error)
	require.Zero(t, got.SubscriptionCount)
}
