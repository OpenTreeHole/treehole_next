package models

import (
	"fmt"
	"strconv"
	"time"

	"golang.org/x/exp/maps"

	"github.com/gofiber/fiber/v2"
	"github.com/opentreehole/go-common"
	"golang.org/x/exp/slices"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/plugin/dbresolver"

	"hash/fnv"
	"treehole_next/config"
	"treehole_next/utils"
)

type Hole struct {
	/// saved fields
	ID        int            `json:"id" gorm:"primaryKey"`
	CreatedAt time.Time      `json:"time_created" gorm:"not null;index:idx_hole_div_cre,priority:2,sort:desc"`
	UpdatedAt time.Time      `json:"time_updated" gorm:"not null;index:idx_hole_div_upd,priority:2,sort:desc"`
	DeletedAt gorm.DeletedAt `json:"time_deleted,omitempty" gorm:"index"`

	/// base info

	// 浏览量
	View int `json:"view" gorm:"not null;default:0"`

	// 回复量（即该洞下 floor 的数量 - 1）
	Reply int `json:"reply" gorm:"not null;default:0"`

	// 是否隐藏，隐藏的洞用户不可见，管理员可见
	Hidden bool `json:"hidden" gorm:"not null;default:false"`

	// 锁定帖子，如果锁定则非管理员无法发帖，也无法修改已有发帖
	Locked bool `json:"locked" gorm:"not null;default:false"`

	// 冻结帖子，如果冻结则发帖不会更新 UpdatedAt
	Frozen bool `json:"-" gorm:"not null;default:false"`

	Good bool `json:"good" gorm:"not null;default:false"`

	NoPurge bool `json:"no_purge" gorm:"not null;default:false"`

	/// association info, should add foreign key

	// 所属 division 的 id
	DivisionID int `json:"division_id" gorm:"not null;index:idx_hole_div_upd,priority:1;index:idx_hole_div_cre,priority:1"`

	// 洞主 id，管理员不可见
	UserID int `json:"-" gorm:"not null"`

	// tag 列表；不超过 10 个
	Tags Tags `json:"tags" gorm:"many2many:hole_tags;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`

	// 楼层列表
	Floors Floors `json:"-" gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`

	// 匿名映射表
	Mapping Users `json:"-" gorm:"many2many:anonyname_mapping;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`

	// UserSubscriptionHoles
	UserSubscription Users `json:"-" gorm:"many2many:user_subscription;constraint:OnUpdate:CASCADE,OnDelete:CASCADE;"`

	FavoriteCount     int `json:"favorite_count" gorm:"not null;default:0"`
	SubscriptionCount int `json:"subscription_count" gorm:"not null;default:0"`

	/// generated field

	// 兼容旧版 id
	HoleID int `json:"hole_id" gorm:"-:all"`

	// 冻结状态，仅管理员可见 true
	// FrozenFrontend *bool `json:"frozen,omitempty" gorm:"-:all"`
	// FrozenFrontend *bool `json:"frozen" gorm:"-:all"`
	// Compatibility for Swift client
	FrozenFrontend bool `json:"frozen" gorm:"-:all"`

	// 返回给前端的楼层列表，包括首楼、尾楼和预加载的前 n 个楼层
	HoleFloor struct {
		FirstFloor *Floor `json:"first_floor"` // 首楼
		LastFloor  *Floor `json:"last_floor"`  // 尾楼
		Floors     Floors `json:"prefetch"`    // 预加载的楼层
	} `json:"floors" gorm:"-:all"`

	// AI 摘要可用性，仅用于序列化
	AISummaryAvailable bool `json:"ai_summary_available" gorm:"-"`
}

func (hole *Hole) GetID() int {
	return hole.ID
}

func (hole *Hole) CacheName() string {
	return fmt.Sprintf("hole_%d", hole.ID)
}

func (hole *Hole) SummaryCacheName() string {
	var step int
	if hole.Reply <= config.Config.SummaryReplyBoundary1 {
		step = config.Config.SummarySteps
	} else if hole.Reply > config.Config.SummaryReplyBoundary1 && hole.Reply <= config.Config.SummaryReplyBoundary2 {
		step = config.Config.SummarySteps * 2
	} else if hole.Reply > config.Config.SummaryReplyBoundary2 && hole.Reply <= config.Config.SummaryReplyBoundary3 {
		step = config.Config.SummarySteps * 4
	} else {
		step = config.Config.SummarySteps * 10
	}
	return fmt.Sprintf("AISummary_%d_v%d", hole.ID, hole.Reply-hole.Reply%step)
}

type Holes []*Hole

func IsHolesExist(tx *gorm.DB, holeID []int) bool {
	var num int64
	tx.Model(&Hole{}).Where("id in ?", holeID).Count(&num)
	return num == int64(len(holeID))
}

/**************
	get hole methods
 *******************/

const HoleCacheExpire = time.Minute * 10

func loadTags(holes Holes) (err error) {
	if len(holes) == 0 {
		return nil
	}
	holeIDs := utils.Models2IDSlice(holes)
	for _, hole := range holes {
		hole.Tags = Tags{}
	}

	var holeTags HoleTags
	err = DB.Where("hole_id in ?", holeIDs).Find(&holeTags).Error
	if err != nil {
		return err
	}

	mapping := make(map[int][]int)
	tagIDs := make(map[int]bool)
	for _, holeTag := range holeTags {
		mapping[holeTag.HoleID] = append(mapping[holeTag.HoleID], holeTag.TagID)
		tagIDs[holeTag.TagID] = true
	}

	var tags Tags
	err = DB.Where("id in ?", maps.Keys(tagIDs)).Find(&tags).Error
	if err != nil {
		return err
	}

	tagMap := make(map[int]*Tag)
	for _, tag := range tags {
		// remove sensitive tags
		if !tag.Sensitive() {
			tagMap[tag.ID] = tag
		}
	}

	for _, hole := range holes {
		for _, tagID := range mapping[hole.ID] {
			if tagMap[tagID] != nil {
				hole.Tags = append(hole.Tags, tagMap[tagID])
			}
		}
	}

	return nil
}

func loadFloors(holes Holes) error {
	if len(holes) == 0 {
		return nil
	}
	holeIDs := utils.Models2IDSlice(holes)

	// load all floors with holeIDs and ranking < HoleFloorSize or the last floor
	// sorted by hole_id asc first and ranking asc second
	var floors Floors
	//err := DB.Raw(`select * from (
	//SELECT id, content, anonyname, created_at, updated_at, deleted, fold, hole_id, user_id, special_tag,
	//reply_to, modified, ranking, dislike, is_sensitive, is_actual_sensitive, `+"`like`"+`FROM (
	//   SELECT *,
	//          ROW_NUMBER() OVER (PARTITION BY hole_id ORDER BY id) AS row_num
	//   FROM floor
	//   WHERE hole_id IN ? and ((is_sensitive = 0 AND is_actual_sensitive IS NULL) OR is_actual_sensitive = 0)
	//) AS ranked_floors
	//WHERE row_num <= ?
	//Union
	//SELECT id, content, anonyname, created_at, updated_at, deleted, fold, hole_id, user_id, special_tag,
	//reply_to, modified, ranking, dislike, is_sensitive, is_actual_sensitive, `+"`like`"+`FROM (
	//   SELECT *,
	//          ROW_NUMBER() OVER (PARTITION BY hole_id ORDER BY id desc) AS row_num
	//   FROM floor
	//   WHERE hole_id IN ? and ((is_sensitive = 0 AND is_actual_sensitive IS NULL) OR is_actual_sensitive = 0)
	//) AS ranked_floors
	//WHERE row_num = 1
	//) f order by hole_id, id`, holeIDs, config.Config.HoleFloorSize, holeIDs).Scan(&floors).Error
	err := DB.
		Raw(
			// using file sort
			`SELECT * FROM (? UNION ?) f ORDER BY hole_id, ranking`,
			// use index(idx_hole_ranking), type range, use MRR
			DB.Model(&Floor{}).Where("hole_id in ? and ranking < ?", holeIDs, config.Config.HoleFloorSize),

			// UNION, remove duplications
			// use index(idx_hole_ranking), type eq_ref
			DB.Model(&Floor{}).Where(
				"(hole_id, ranking) in (?)",
				// use index(PRIMARY), type range
				DB.Model(&Hole{}).Select("id", "reply").Where("id in ?", holeIDs),
			),
		).Scan(&floors).Error
	if err != nil {
		return err
	}
	if len(floors) == 0 {
		return nil
	}

	/*
			Bind floors to hole.
			Note that floor is grouped by hole_id in hole_id asc order
		and hole is in random order, so we have to find hole_id those floors
		belong to both at the beginning and after floor group has changed.
			To bind, we use two pointers. Binding occurs when the floor's hole_id
		has changed, or when the floor is the last floor.
			The complexity is O(m*n), where m is the number of holes and
		n is the number of floors. Given that m is relatively small,
		the complexity is acceptable.
	*/
	var left, right int
	index := slices.IndexFunc(holes, func(hole *Hole) bool {
		return hole.ID == floors[0].HoleID
	})
	for _, floor := range floors {
		if floor.HoleID != holes[index].ID {
			holes[index].Floors = floors[left:right]
			left = right
			index = slices.IndexFunc(holes, func(hole *Hole) bool {
				return hole.ID == floor.HoleID
			})
		}
		right++
	}
	holes[index].Floors = floors[left:right]

	for _, hole := range holes {
		hole.SetHoleFloor()
	}

	return nil
}

func (hole *Hole) Preprocess(c *fiber.Ctx) error {
	return Holes{hole}.Preprocess(c)
}

func (holes Holes) Preprocess(c *fiber.Ctx) error {
	notInCache := make(Holes, 0, len(holes))

	for _, hole := range holes {
		// 禁用 hole cache：统一视为不在缓存中，强制走后续 UpdateHoleCache 加载逻辑
		//cachedHole := new(Hole)
		//ok := utils.GetCache(hole.CacheName(), &cachedHole)
		//if !ok {
		//	notInCache = append(notInCache, hole)
		//} else {
		//	*hole = *cachedHole
		//}
		notInCache = append(notInCache, hole)
	}

	if len(notInCache) > 0 {
		err := UpdateHoleCache(notInCache)
		if err != nil {
			return err
		}
	}

	// preprocess floors after load from hole cache
	floors := make(Floors, 0)
	for _, hole := range holes {
		hole.SetHoleFloor()
		floors = append(floors, hole.Floors...)
		// set ai_summary_available
		uid, _ := common.GetUserID(c)

		// for users in whitelist or whitelist is empty, AISummaryAvailable is true,
		hole.AISummaryAvailable = config.Config.WhiteListUserIds == nil || slices.Contains(config.Config.WhiteListUserIds, uid)
		if !hole.AISummaryAvailable {
			h := fnv.New32a()
			h.Write([]byte(strconv.Itoa(uid)))
			if int(h.Sum32())%100 < int(100*config.Config.WhiteListRate) {
				hole.AISummaryAvailable = true
			}
		}
		hole.AISummaryAvailable = hole.AISummaryAvailable && !(hole.Locked || hole.Hidden || hole.Frozen)
		for _, tag := range hole.Tags {
			if len(tag.Name) > 0 && tag.Name[0] == '*' {
				hole.AISummaryAvailable = false
				break
			}
		}
		if hole.AISummaryAvailable {
			err := DB.Transaction(func(tx *gorm.DB) error {
				query := tx.Model(&Floor{}).Where("hole_id = ?", hole.ID)
				var contentSum int64
				var sensitiveCount int64

				contentSumQuery := "SUM(CHAR_LENGTH(content))"
				if DB.Dialector.Name() == "sqlite" {
					contentSumQuery = "SUM(LENGTH(content))"
				}

				err := query.Select(fmt.Sprintf("COALESCE(%s, 0)", contentSumQuery)).Scan(&contentSum).Error
				if err != nil {
					return err
				}

				hole.AISummaryAvailable = hole.Reply > config.Config.SummaryFloorLimit || contentSum >= config.Config.SummaryContentLimit // || utils.GetCache("AISummary"+strconv.Itoa(hole.ID), &discard)

				if hole.AISummaryAvailable {
					query.Where("is_sensitive = ? AND is_actual_sensitive IS NULL", true).Count(&sensitiveCount)
					if sensitiveCount > 0 {
						hole.AISummaryAvailable = false
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
	}
	err := floors.Preprocess(c)
	if err != nil {
		return err
	}

	// Set FrozenFrontend field for admin users only
	// If there's an error getting user info, silently skip (safe default: don't show frozen field)
	user, err := GetCurrLoginUser(c)
	if err == nil {
		for _, hole := range holes {
			// compatibility for swift client
			hole.FrozenFrontend = user.IsAdmin && hole.Frozen
		}
	}

	//user, err := GetUser(c)
	//if err != nil {
	//	return err
	//}
	//
	//// only admin can see hole is hidden
	//if !user.IsAdmin {
	//	for i, hole := range holes {
	//		err = holes[i].Floors.Preprocess(c)
	//		if err != nil {
	//			return err
	//		}
	//		hole.Hidden = false
	//	}
	//}

	return nil
}

func UpdateHoleCache(holes Holes) (err error) {
	err = loadFloors(holes)
	if err != nil {
		return
	}

	err = loadTags(holes)
	if err != nil {
		return
	}

	for _, hole := range holes {
		err = utils.SetCache(hole.CacheName(), hole, HoleCacheExpire)
		if err != nil {
			return
		}
	}
	return
}

// MakeHoleQuerySet 构建树洞查询集。若传入 tx 则基于该 DB，否则使用全局 DB。
func MakeHoleQuerySet(c *fiber.Ctx, tx ...*gorm.DB) (*gorm.DB, error) {
	db := DB
	if len(tx) > 0 && tx[0] != nil {
		db = tx[0]
	}
	db = db.Model(&Hole{})
	user, err := GetCurrLoginUser(c)
	if err != nil {
		return nil, err
	}
	enabled, err := ContentFilterEnabled(c)
	if err != nil {
		return nil, err
	}
	if enabled {
		db = FilterHoles(db, user.ID)
	}
	if user.IsAdmin {
		return db.Unscoped(), nil
	}
	return db.Where("hole.hidden = ?", false), nil
}

// MakeActiveHoleQuerySet applies the request visibility policy while retaining
// the default soft-delete behavior. It is intended for active collections such
// as favorites, subscriptions and pinned holes; administrators may review
// hidden holes there, but deleted collection entries stay omitted.
func MakeActiveHoleQuerySet(c *fiber.Ctx, tx ...*gorm.DB) (*gorm.DB, error) {
	db, err := MakeHoleQuerySet(c, tx...)
	if err != nil {
		return nil, err
	}
	return db.Where("hole.deleted_at IS NULL"), nil
}

// MakeQuerySet 构建带分页与排序的树洞查询集。若传入 tx 则基于该 DB，否则使用全局 DB。
func (holes Holes) MakeQuerySet(offset common.CustomTime, size int, order string, c *fiber.Ctx, tx ...*gorm.DB) (*gorm.DB, error) {
	querySet, err := MakeHoleQuerySet(c, tx...)
	if err != nil {
		return nil, err
	}
	if order == "time_created" || order == "created_at" {
		return querySet.
			Where("hole.created_at < ?", offset.Time).
			Order("hole.created_at desc").Limit(size), nil
	}
	return querySet.
		Where("hole.updated_at < ?", offset.Time).
		Order("hole.updated_at desc").Limit(size), nil
}

/************************
	create and modify hole methods
 ************************/

// SetHoleFloor godoc
// set hole.HoleFloor from hole.Floors or hole.HoleFloor.Floors
// if Floors is not empty, set HoleFloor.Floors from Floors, in case loading from database
// if Floors is empty, set HoleFloor.Floors from HoleFloor.Floors, in case loading from cache
func (hole *Hole) SetHoleFloor() {
	if len(hole.Floors) != 0 {
		holeFloorSize := len(hole.Floors)

		hole.HoleFloor.FirstFloor = hole.Floors[0]
		hole.HoleFloor.LastFloor = hole.Floors[holeFloorSize-1]
		if holeFloorSize <= config.Config.HoleFloorSize {
			hole.HoleFloor.Floors = hole.Floors
		} else {
			hole.HoleFloor.Floors = hole.Floors[0 : holeFloorSize-1]
		}
	} else if len(hole.HoleFloor.Floors) != 0 {
		// 来自 cache：hole.Floors 为 json:"-" 未反序列化故为空，HoleFloor 已有正确的 prefetch，而 FirstFloor/LastFloor 会多一些错误的字段，额外处理很麻烦
		// Don't use hole cache and never run here expectedly because of error FirstFloor/LastFloor
		// "mention": null,
		// "floor_id": 0,
		// "fold": null,
		// any more fields?
		hole.HoleFloor.FirstFloor = hole.HoleFloor.Floors[0]
		hole.HoleFloor.LastFloor = hole.HoleFloor.Floors[len(hole.HoleFloor.Floors)-1]
		hole.Floors = hole.HoleFloor.Floors
	}

	//for _, floor := range hole.HoleFloor.Floors {
	//	floor.SetDefaults(c)
	//}
	//hole.HoleFloor.FirstFloor.SetDefaults(c)
	//if hole.HoleFloor.FirstFloor.Content == "" {
	//	hole.Hidden = true
	//}
	//hole.HoleFloor.LastFloor.SetDefaults(c)
}

func (hole *Hole) Create(tx *gorm.DB, user *User, tagNames []string, c *fiber.Ctx) (err error) {
	uid, err := FilterUserID(c)
	if err != nil {
		return err
	}
	if err := RequireVisibleDivision(tx, uid, hole.DivisionID); err != nil {
		return err
	}
	// Create hole.Tags, in different sql session
	hole.Tags, err = FindOrCreateTags(tx, user, tagNames, uid)
	if err != nil {
		return err
	}

	var firstFloor = hole.Floors[0]

	// Find floor.Mentions, in different sql session
	firstFloor.Mention, err = LoadFloorMentions(c, tx, firstFloor.Content)
	if err != nil {
		return err
	}

	err = tx.Clauses(dbresolver.Write).Transaction(func(tx *gorm.DB) error {
		// Create hole
		err = tx.Omit(clause.Associations).Create(&hole).Error
		if err != nil {
			return err
		}
		firstFloor.HoleID = hole.ID

		// Create hole_tags association only
		err = tx.Omit("Tags.*", "UpdatedAt").Select("Tags").Save(&hole).Error
		if err != nil {
			return err
		}

		// Update tag temperature
		err = tx.Model(&hole.Tags).Update("temperature", gorm.Expr("temperature + 1")).Error
		if err != nil {
			return err
		}

		// New anonyname
		firstFloor.Anonyname, err = NewAnonyname(tx, hole.ID, hole.UserID)
		if err != nil {
			return err
		}

		// Create floor, set floor_mention association in AfterCreate hook
		return tx.Omit(clause.Associations).Create(&firstFloor).Error
	})
	// transaction commit here
	if err != nil {
		return err
	}

	// set hole.HoleFloor
	hole.SetHoleFloor()

	// half preprocess hole.Floor
	err = firstFloor.SetDefaults(c)
	if err != nil {
		return err
	}

	// index
	if !firstFloor.Sensitive() {
		go FloorIndex(FloorModel{
			ID:        firstFloor.ID,
			UpdatedAt: time.Now(),
			Content:   firstFloor.Content,
		})
	} else {
		firstFloor.SendSensitive(tx)
		// firstFloor.Content = ""
	}

	hole.HoleHook()

	// store into cache
	return utils.SetCache(hole.CacheName(), hole, HoleCacheExpire)
}

func (hole *Hole) AfterCreate(_ *gorm.DB) (err error) {
	hole.HoleID = hole.ID
	return nil
}

func (hole *Hole) AfterFind(_ *gorm.DB) (err error) {
	hole.HoleID = hole.ID
	return nil
}

func (holes Holes) RemoveIf(delCondition func(*Hole) bool) Holes {
	result := make(Holes, 0, len(holes))
	for _, v := range holes {
		if !delCondition(v) {
			result = append(result, v)
		}
	}
	return result
}

func (hole *Hole) HoleHook() {
	if hole == nil {
		return
	}
	var notifyMessage string
	if hole.HoleFloor.FirstFloor != nil && !hole.HoleFloor.FirstFloor.Sensitive() {
		notifyMessage = fmt.Sprintf("#%d\n\n%s", hole.ID, hole.HoleFloor.FirstFloor.Content)
	} else {
		notifyMessage = fmt.Sprintf("#%d\n", hole.ID)
	}

	if hole.DivisionID == 4 {
		utils.Notify(utils.NotificationTargetQQUser, notifyMessage)
		utils.Notify(utils.NotificationTargetFeishuDivision, notifyMessage)
	}

	for _, tag := range hole.Tags {
		if tag == nil {
			continue
		}
		switch tag.Name {
		case "@物理大神":
			utils.Notify(utils.NotificationTargetQQPhysicsGroup, notifyMessage)
		case "@码上辅导":
			utils.Notify(utils.NotificationTargetQQCodingGroup, notifyMessage)
		}
	}
}

func (hole *Hole) RecalculateStats() {
	var favoriteCount int64
	var subscriptionCount int64

	// Recalculate the stats for the hole
	DB.Model(&UserFavorite{}).Where("hole_id = ?", hole.ID).Count(&favoriteCount)
	DB.Model(&UserSubscription{}).Where("hole_id = ?", hole.ID).Count(&subscriptionCount)

	hole.FavoriteCount = int(favoriteCount)
	hole.SubscriptionCount = int(subscriptionCount)

	// Update the hole in the database
	DB.Save(hole)

	// Update the cache
	err := utils.SetCache(hole.CacheName(), hole, HoleCacheExpire)
	if err != nil {
		return
	}
}
