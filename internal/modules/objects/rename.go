package objects

import (
	"context"
	"database/sql"
	"log"
	"slices"
	"strings"

	"github.com/fastcrm/qcore/internal/platform"
	"github.com/fastcrm/qcore/internal/records"
)

// markEarlier gives the custom objects and fields made before names were
// marked the same "c_" mark new ones get, so no CRM holds both kinds. Each
// rename moves the rows, the definitions and everything that points at the
// name, and happens whole or not at all. A name whose marked form is taken, or
// that a built-in uses, is left as it is and keeps working. Nothing here can
// stop set-up: a failure is logged and the CRM opens as it was.
func (m *module) markEarlier(ctx context.Context, t *platform.Tenant) error {
	m.writes.Lock()
	defer m.writes.Unlock()
	var kept []string
	err := t.DB.Update(ctx, func(tx *sql.Tx) error {
		objects, err := readAll[Object](ctx, tx, `SELECT data FROM m_objects_entities WHERE instr(name, '__del') = 0 ORDER BY name`)
		if err != nil {
			return err
		}
		// one renames inside a savepoint, so a failure undoes only that name.
		one := func(what string, rename func() error) error {
			if _, err := tx.ExecContext(ctx, `SAVEPOINT mark`); err != nil {
				return err
			}
			if err := rename(); err != nil {
				kept = append(kept, what+" ("+err.Error()+")")
				if _, err := tx.ExecContext(ctx, `ROLLBACK TO mark`); err != nil {
					return err
				}
			}
			_, err := tx.ExecContext(ctx, `RELEASE mark`)
			return err
		}
		for i, object := range objects {
			from, to := object.Name, custom(object.Name)
			if !object.IsCustom || from == to {
				continue
			}
			err := one(from, func() error {
				if builtIn(from, "") {
					return platform.Conflict("a built-in object has this name")
				}
				if !identifier.MatchString(to) {
					return platform.Conflict("the marked name is too long")
				}
				if _, taken, err := loadObject(ctx, tx, to); err != nil || taken {
					return cmpOr(err, platform.Conflict("%s already exists", to))
				}
				if taken, err := records.NameTaken(ctx, tx, to, ""); err != nil || taken {
					return cmpOr(err, platform.Conflict("%s already holds rows", to))
				}
				if err := records.RenameEntity(ctx, tx, from, to); err != nil {
					return err
				}
				object.Name = to
				if err := saveObject(ctx, tx, object); err != nil {
					return err
				}
				for _, statement := range []string{
					`DELETE FROM m_objects_entities WHERE name = ?1`,
					`UPDATE m_objects_fields SET entity = ?2, data = json_set(data, '$.entity', ?2) WHERE entity = ?1`,
					`UPDATE m_objects_fields SET data = json_set(data, '$.link_entity', ?2) WHERE json_extract(data, '$.link_entity') = ?1`,
					// What an earlier removal left hidden under the name moves too, so
					// removing the object later still clears it.
					`UPDATE m_objects_entities SET data = json_set(data, '$.name', ?2 || substr(name, length(?1) + 1)),
						name = ?2 || substr(name, length(?1) + 1) WHERE substr(name, 1, length(?1) + 5) = ?1 || '__del'`,
					`UPDATE m_objects_fields SET data = json_set(data, '$.entity', ?2 || substr(entity, length(?1) + 1)),
						entity = ?2 || substr(entity, length(?1) + 1) WHERE substr(entity, 1, length(?1) + 5) = ?1 || '__del'`,
				} {
					if _, err := tx.ExecContext(ctx, statement, from, to); err != nil {
						return err
					}
				}
				objects[i] = object
				return m.app.Renamed(ctx, tx, platform.Rename{Entity: from, To: to})
			})
			if err != nil {
				return err
			}
		}
		for _, object := range objects {
			fields, err := loadFields(ctx, tx, object.Name)
			if err != nil {
				return err
			}
			for i, f := range fields {
				from, to := f.Name, custom(f.Name)
				if !f.IsCustom || f.IsVirtual || from == to {
					continue
				}
				err := one(object.Name+"."+from, func() error {
					// Tasks got built-in fields after names were marked; what the
					// owner had under those names makes room.
					if builtIn(object.Name, from) && !(object.Name == "tasks" && slices.Contains(addedToTasks, from)) {
						return platform.Conflict("a built-in field has this name")
					}
					if !identifier.MatchString(to) {
						return platform.Conflict("the marked name is too long")
					}
					marked := f
					marked.Name = to
					if clash(marked, slices.Concat(fields[:i], fields[i+1:])) {
						return platform.Conflict("%s already exists", to)
					}
					for _, name := range []string{to, lookupNameField(to)} {
						if name != to && f.Type != "link" {
							continue
						}
						if taken, err := records.NameTaken(ctx, tx, object.Name, name); err != nil || taken {
							return cmpOr(err, platform.Conflict("%s already holds values", name))
						}
					}
					if err := records.RenameField(ctx, tx, object.Name, from, to); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `DELETE FROM m_objects_fields WHERE entity = ? AND name = ?`, object.Name, from); err != nil {
						return err
					}
					if err := saveField(ctx, tx, marked); err != nil {
						return err
					}
					// The object's own display and search settings follow.
					shown := strings.Split(object.DisplayField, ",")
					if slices.Contains(shown, from) || slices.Contains(object.SearchFields, from) {
						swap := func(names []string) []string {
							for i, name := range names {
								if name == from {
									names[i] = to
								}
							}
							return names
						}
						object.DisplayField, object.SearchFields = strings.Join(swap(shown), ","), swap(slices.Clone(object.SearchFields))
						if err := saveObject(ctx, tx, object); err != nil {
							return err
						}
					}
					fields[i] = marked
					return m.app.Renamed(ctx, tx, platform.Rename{Entity: object.Name, Field: from, To: to})
				})
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		log.Printf("objects: %s: earlier custom names were not marked: %v", t.ID, err)
	}
	for _, name := range kept {
		log.Printf("objects: %s: kept the earlier custom name %s", t.ID, name)
	}
	return nil
}

// builtIn reports whether a standard object, or one of its fields, has the name.
func builtIn(entity, field string) bool {
	for _, standard := range standardObjects() {
		if standard.name != entity {
			continue
		}
		return field == "" || slices.ContainsFunc(standard.definitions(), func(f Field) bool { return f.Name == field })
	}
	return false
}

func cmpOr(err, otherwise error) error {
	if err != nil {
		return err
	}
	return otherwise
}
