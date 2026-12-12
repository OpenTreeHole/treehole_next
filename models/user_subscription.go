package models

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/plugin/dbresolver"
)

type UserSubscription struct {
	UserID    int       `json:"user_id" gorm:"primaryKey"`
	HoleID    int       `json:"hole_id" gorm:"primaryKey"`
	CreatedAt time.Time `json:"time_created"`
}

type UserSubscriptions []UserSubscription

func (UserSubscription) TableName() string {
	return "user_subscription"
}

func UserGetSubscriptionData(tx *gorm.DB, userID int) ([]int, error) {
	data := make([]int, 0, 10)
	err := CollectionIDs(tx, userID).Clauses(dbresolver.Write).Model(&UserSubscription{}).Where("user_id = ?", userID).Order("created_at").Pluck("hole_id", &data).Error
	return data, err
}

func AddUserSubscription(tx *gorm.DB, userID int, holeID int) error {
	if err := lockCollectionHole(tx, holeID); err != nil {
		return err
	}
	sub := UserSubscription{UserID: userID, HoleID: holeID, CreatedAt: time.Now()}
	inserted, err := insertCollectionRow(tx, &sub)
	if err != nil {
		return err
	}
	if !inserted {
		return tx.Model(&UserSubscription{}).Where("user_id = ? AND hole_id = ?", userID, holeID).
			UpdateColumn("created_at", sub.CreatedAt).Error
	}
	return tx.Model(&Hole{}).Where("id = ?", holeID).UpdateColumn("subscription_count", gorm.Expr("subscription_count + 1")).Error
}

func RemoveUserSubscription(tx *gorm.DB, userID int, holeID int) error {
	if err := lockCollectionHole(tx, holeID); err != nil {
		return err
	}
	result := tx.Where("user_id = ? AND hole_id = ?", userID, holeID).Delete(&UserSubscription{})
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	return tx.Model(&Hole{}).Where("id = ? AND subscription_count > 0", holeID).
		UpdateColumn("subscription_count", gorm.Expr("subscription_count - 1")).Error
}
