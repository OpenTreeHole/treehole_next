package models

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestMySQLCollectionCounters(t *testing.T) {
	for _, foundRows := range []bool{false, true} {
		t.Run(fmt.Sprintf("clientFoundRows=%t", foundRows), func(t *testing.T) { testCollectionCounters(t, foundRows) })
	}
}

func testCollectionCounters(t *testing.T, foundRows bool) {
	const workers = 12
	db := newWriteTestDB(t, workers, foundRows)
	hole := Hole{DivisionID: 1, UserID: 1}
	require.NoError(t, db.Create(&hole).Error)
	for uid := 1; uid <= workers; uid++ {
		require.NoError(t, db.Create(&FavoriteGroup{FavoriteGroupID: 1, UserID: uid, Name: "test"}).Error)
	}

	// Like the HTTP handlers, open a consistent read before the mutation.
	// Synchronize the readers to exercise stale REPEATABLE READ snapshots.
	run := func(label string, change func(*gorm.DB, int) error) {
		txs := make([]*gorm.DB, workers)
		for i := range txs {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.True(t, IsHolesExist(tx, []int{hole.ID}))
			txs[i] = tx
		}
		parallelWrites(t, workers, label, func(i int) error {
			tx := txs[i]
			if err := change(tx, i); err != nil {
				tx.Rollback()
				return err
			}
			return tx.Commit().Error
		})
	}
	check := func(favs, subs int) {
		t.Helper()
		var got Hole
		require.NoError(t, db.First(&got, hole.ID).Error)
		require.Equal(t, favs, got.FavoriteCount)
		require.Equal(t, subs, got.SubscriptionCount)
		var count int64
		require.NoError(t, db.Model(&UserFavorite{}).Where("hole_id=?", hole.ID).Count(&count).Error)
		require.EqualValues(t, favs, count)
		require.NoError(t, db.Model(&UserSubscription{}).Where("hole_id=?", hole.ID).Count(&count).Error)
		require.EqualValues(t, subs, count)
		var mismatches int64
		require.NoError(t, db.Raw(`SELECT COUNT(*) FROM favorite_groups g WHERE g.count <>
 (SELECT COUNT(*) FROM user_favorites f WHERE f.user_id=g.user_id AND f.favorite_group_id=g.favorite_group_id)`).Scan(&mismatches).Error)
		require.Zero(t, mismatches)
	}
	run("duplicate favorite", func(tx *gorm.DB, _ int) error { return AddUserFavorite(tx, 1, hole.ID, 1) })
	check(1, 0)
	run("duplicate unfavorite", func(tx *gorm.DB, _ int) error { return DeleteUserFavorite(tx, 1, hole.ID, 1) })
	check(0, 0)
	run("duplicate subscribe", func(tx *gorm.DB, _ int) error { return AddUserSubscription(tx, 1, hole.ID) })
	check(0, 1)
	run("duplicate unsubscribe", func(tx *gorm.DB, _ int) error { return RemoveUserSubscription(tx, 1, hole.ID) })
	check(0, 0)
	run("distinct users subscribe", func(tx *gorm.DB, i int) error { return AddUserSubscription(tx, i+1, hole.ID) })
	check(0, workers)
	run("distinct users favorite", func(tx *gorm.DB, i int) error { return AddUserFavorite(tx, i+1, hole.ID, 1) })
	check(workers, workers)
	run("distinct users unsubscribe", func(tx *gorm.DB, i int) error { return RemoveUserSubscription(tx, i+1, hole.ID) })
	check(workers, 0)
	run("distinct users unfavorite", func(tx *gorm.DB, i int) error { return DeleteUserFavorite(tx, i+1, hole.ID, 1) })
	check(0, 0)
	rollback := fmt.Errorf("rollback both writes")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		if err := AddUserFavorite(tx, 1, hole.ID, 1); err != nil {
			return err
		}
		if err := AddUserSubscription(tx, 1, hole.ID); err != nil {
			return err
		}
		return rollback
	}), rollback)
	check(0, 0)
}
