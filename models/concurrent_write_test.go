package models

import (
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
	"gorm.io/plugin/dbresolver"
)

// Opt-in only. Use a disposable MySQL 8 container published on a random
// loopback port. Each run creates its own database and uses only synthetic rows.
func newWriteTestDB(t *testing.T, workers int, foundRows bool) *gorm.DB {
	t.Helper()
	port := os.Getenv("DANXI_TEST_MYSQL_PORT")
	if port == "" {
		t.Skip("set DANXI_TEST_MYSQL_PORT for local MySQL integration test")
	}
	n, err := strconv.ParseUint(port, 10, 16)
	if err != nil || n == 0 {
		t.Fatal("invalid test port")
	}
	dsn := fmt.Sprintf("root@tcp(127.0.0.1:%d)/", n)
	admin, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	name := fmt.Sprintf("danxi_write_test_%d", time.Now().UnixNano())
	if _, err = admin.Exec("CREATE DATABASE " + name + " CHARACTER SET utf8mb4"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec("DROP DATABASE " + name); err != nil {
			t.Error(err)
		}
	})
	db, err := gorm.Open(mysql.Open(dsn+name+"?parseTime=true&clientFoundRows="+strconv.FormatBool(foundRows)), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	pool.SetMaxOpenConns(workers + 2)
	pool.SetMaxIdleConns(workers)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(db.Use(dbresolver.Register(dbresolver.Config{})))
	must(db.SetupJoinTable(&Hole{}, "Mapping", &AnonynameMapping{}))
	must(db.SetupJoinTable(&User{}, "UserLikedFloors", &FloorLike{}))
	must(db.SetupJoinTable(&Message{}, "Users", &MessageUser{}))
	must(db.SetupJoinTable(&User{}, "UserSubscription", &UserSubscription{}))
	must(db.AutoMigrate(&Division{}, &Tag{}, &User{}, &Floor{}, &Hole{}, &FavoriteGroup{}, &UserFavorite{}))
	must(db.Create(&Division{ID: 1, Name: "test"}).Error)
	for i := 1; i <= workers+1; i++ {
		must(db.Create(&User{ID: i}).Error)
	}
	return db
}

func parallelWrites(t *testing.T, workers int, label string, fn func(int) error) {
	t.Helper()
	var wg sync.WaitGroup
	start := make(chan struct{})
	failures := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			if e := fn(i); e != nil {
				failures <- e
			}
		}(i)
	}
	close(start)
	wg.Wait()
	close(failures)
	if len(failures) > 0 {
		t.Errorf("%s: %d failures, first: %v", label, len(failures), <-failures)
	}
}

func TestMySQLConcurrentWrites(t *testing.T) {
	const workers = 12
	db := newWriteTestDB(t, workers, false)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	tags := Tags{{Name: "alpha"}, {Name: "beta"}}
	must(db.Create(&tags).Error)
	post := func(uid int) *Hole {
		return &Hole{
			DivisionID: 1, UserID: uid,
			Tags:   Tags{{ID: tags[0].ID}, {ID: tags[1].ID}},
			Floors: Floors{{UserID: uid, Content: "post"}},
		}
	}
	const rounds = 8
	for r := 0; r < rounds; r++ {
		h := post(1)
		must(h.insertPost(db))
		parallelWrites(t, workers, "replies", func(i int) error {
			uid := 2
			if r%2 != 0 {
				uid += i
			}
			f := &Floor{HoleID: h.ID, UserID: uid, Content: "reply"}
			return f.insertReply(db, &Hole{ID: h.ID})
		})
		var rows struct{ N, MaxRank, DistinctRanks, Names int }
		must(db.Raw(`SELECT COUNT(*) n, MAX(ranking) max_rank,
            COUNT(DISTINCT ranking) distinct_ranks, COUNT(DISTINCT anonyname) names
            FROM floor WHERE hole_id = ?`, h.ID).Scan(&rows).Error)
		want := 2
		if r%2 != 0 {
			want = workers + 1
		}
		var saved Hole
		must(db.First(&saved, h.ID).Error)
		if rows.N != workers+1 || rows.MaxRank != workers || rows.DistinctRanks != workers+1 || rows.Names != want || saved.Reply != workers {
			t.Errorf("reply count=%d, rows=%+v", saved.Reply, rows)
		}
		parallelWrites(t, workers, "posts", func(i int) error {
			p := post(i + 1)
			if i%2 != 0 {
				p.Tags[0], p.Tags[1] = p.Tags[1], p.Tags[0]
			}
			return p.insertPost(db)
		})
	}
	// Abort a post after both the tag update and the association writes.
	// The failed first floor must not leave counters or other rows behind.
	broken := post(1)
	var first Floor
	must(db.First(&first).Error)
	broken.Floors[0].ID = first.ID
	if err := broken.insertPost(db); err == nil {
		t.Fatal("expected duplicate first floor ID to abort post")
	}
	const expected = rounds * (1 + workers)
	for table, want := range map[string]int64{
		"hole": expected, "hole_tags": expected * 2, "floor": expected + workers*rounds,
		"anonyname_mapping": expected + (workers+1)*rounds/2,
	} {
		var count int64
		must(db.Table(table).Count(&count).Error)
		if count != want {
			t.Errorf("%s count=%d, want %d", table, count, want)
		}
	}
	for _, tag := range tags {
		var got Tag
		must(db.First(&got, tag.ID).Error)
		if got.Temperature != expected {
			t.Errorf("tag temperature=%d, want %d", got.Temperature, expected)
		}
	}
}
