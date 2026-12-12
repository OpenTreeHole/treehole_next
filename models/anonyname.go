package models

import (
	"errors"

	"gorm.io/gorm"

	"treehole_next/utils"
)

type AnonynameMapping struct {
	HoleID    int    `json:"hole_id" gorm:"primaryKey"`
	UserID    int    `json:"user_id" gorm:"primaryKey"`
	Anonyname string `json:"anonyname" gorm:"size:32"`
}

func NewAnonyname(tx *gorm.DB, holeID, userID int) (string, error) {
	name := utils.NewRandName()
	return name, tx.Create(&AnonynameMapping{
		HoleID:    holeID,
		UserID:    userID,
		Anonyname: name,
	}).Error
}

// The caller holds the hole row lock until the mapping and reply commit.
func findOrGenerateAnonyname(tx *gorm.DB, holeID, userID int) (string, error) {
	var anonyname string
	err := tx.
		Model(&AnonynameMapping{}).
		Select("anonyname").
		Where("hole_id = ?", holeID).
		Where("user_id = ?", userID).
		Take(&anonyname).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var names []string
			err = tx.
				Model(&AnonynameMapping{}).
				Select("anonyname").
				Where("hole_id = ?", holeID).
				Order("anonyname").
				Scan(&names).Error
			if err != nil {
				return "", err
			}

			anonyname = utils.GenerateName(names)
			err = tx.Create(&AnonynameMapping{
				HoleID:    holeID,
				UserID:    userID,
				Anonyname: anonyname,
			}).Error
			if err != nil {
				return anonyname, err
			}
		} else {
			return "", err
		}
	}
	return anonyname, nil
}
