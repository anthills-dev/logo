package keys

import (
	"database/sql"
	"errors"

	"github.com/pocketbase/pocketbase/core"
	"github.com/pocketbase/pocketbase/migrations"
)

const collection = "api_keys"

func init() {
	migrations.Register(up, down, "1764547200_create_api_keys.go")
}

func up(app core.App) error {
	c := core.NewBaseCollection(collection)
	c.Fields.Add(
		&core.TextField{Name: "name", Required: true, Presentable: true},
		&core.TextField{
			Name:                "key",
			Required:            true,
			Pattern:             `^alk_[a-zA-Z0-9]{40}$`,
			AutogeneratePattern: `alk_[a-zA-Z0-9]{40}`,
			Help:                "Leave empty to generate",
		},
		&core.BoolField{Name: "revoked"},
		&core.AutodateField{Name: "created", OnCreate: true},
		&core.AutodateField{Name: "updated", OnCreate: true, OnUpdate: true},
	)
	c.AddIndex("idx_api_keys_key", true, "`key`", "")
	return app.Save(c)
}

func down(app core.App) error {
	c, err := app.FindCollectionByNameOrId(collection)
	if err != nil {
		return err
	}
	return app.Delete(c)
}

type Store struct {
	app core.App
}

func NewStore(app core.App) *Store {
	return &Store{app: app}
}

func (s *Store) Valid(key string) (bool, error) {
	rec, err := s.app.FindFirstRecordByData(collection, "key", key)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !rec.GetBool("revoked"), nil
}
