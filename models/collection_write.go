package models

import (
	"errors"

	driver "github.com/go-sql-driver/mysql"
	"github.com/opentreehole/go-common"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Lock the parent before inserting the foreign key, so subscribers to a
// popular hole do not have to upgrade shared locks on the same counter row.
// All collection mutations run inside the caller's transaction.
func lockCollectionHole(tx *gorm.DB, holeID int) error {
	var hole Hole
	err := tx.Select("id").Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", holeID).Take(&hole).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return common.NotFound("帖子不存在")
	}
	return err
}

// insertCollectionRow returns true only for a new relation. A handler may have
// already opened a stale snapshot while checking visibility, so rely on the
// unique key instead of a preceding COUNT.
func insertCollectionRow(tx *gorm.DB, row any) (bool, error) {
	// With CLIENT_FOUND_ROWS, MySQL reports one affected row even for a
	// no-op upsert. In that mode distinguish a duplicate from a plain insert.
	if d, ok := tx.Dialector.(*mysql.Dialector); ok && (d.DSNConfig == nil || d.DSNConfig.ClientFoundRows) {
		err := tx.Create(row).Error
		var duplicate *driver.MySQLError
		if errors.Is(err, gorm.ErrDuplicatedKey) || (errors.As(err, &duplicate) && duplicate.Number == 1062) {
			return false, nil
		}
		return err == nil, err
	}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(row)
	return result.RowsAffected == 1, result.Error
}
