package main

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Each account has a separate book per market. The first entry is the default.
// An explicitly empty book prevents deleted entries resurfacing from old orders.
type addressEntry struct {
	ID       string   `json:"id"`
	Delivery delivery `json:"delivery"`
}
type addressChange struct {
	Action, ID  string
	Delivery    delivery
	MakeDefault bool
}

var errAddress = errors.New("invalid or outdated address")

func (d delivery) forMarket(region string) bool {
	return region == "cn" && d.mainland() && d.Zip == "" || region == "us" && d.valid() && d.Phone == ""
}

func loadBook(tx pgx.Tx, a customer, region string) ([]addressEntry, error) {
	var book []addressEntry
	err := tx.QueryRow(ctx, "SELECT entries FROM address_books WHERE customer_id=$1 AND region=$2", a.ID, region).Scan(&book)
	if !errors.Is(err, pgx.ErrNoRows) {
		return book, err
	}
	rows, err := tx.Query(ctx, `SELECT id,shipping FROM orders WHERE owner_hash=$1 AND region=$2 AND shipping IS NOT NULL AND provider IS DISTINCT FROM 'wechat' ORDER BY created DESC`, a.owner(), region)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	book = []addressEntry{}
	for rows.Next() {
		var id string
		var d delivery
		if err := rows.Scan(&id, &d); err != nil {
			return nil, err
		}
		if d.forMarket(region) {
			book = append(book, addressEntry{hash(id)[:24], d})
			break
		}
	}
	return book, rows.Err()
}

func updateBook(tx pgx.Tx, a customer, region string, c addressChange) ([]addressEntry, error) {
	// Lock the owner even before the first book exists.
	var owner string
	if err := tx.QueryRow(ctx, "SELECT id FROM customers WHERE id=$1 FOR UPDATE", a.ID).Scan(&owner); err != nil {
		return nil, err
	}
	book, err := loadBook(tx, a, region)
	if err != nil {
		return nil, err
	}
	idx := slices.IndexFunc(book, func(e addressEntry) bool { return e.ID == c.ID })
	switch c.Action {
	case "save", "checkout":
		if !c.Delivery.forMarket(region) {
			return nil, errAddress
		}
		if c.ID != "" {
			if idx < 0 || c.Action == "checkout" && book[idx].Delivery != c.Delivery {
				return nil, errAddress
			}
			book[idx].Delivery = c.Delivery
		} else {
			idx = slices.IndexFunc(book, func(e addressEntry) bool { return e.Delivery == c.Delivery })
			if idx < 0 {
				if len(book) >= 50 {
					if c.Action == "checkout" {
						return book, nil
					}
					return nil, errAddress
				}
				idx = len(book)
				book = append(book, addressEntry{token(12), c.Delivery})
			}
		}
	case "default":
		if idx < 0 {
			return nil, errAddress
		}
		c.MakeDefault = true
	case "delete":
		if idx < 0 {
			return nil, errAddress
		}
		book = slices.Delete(book, idx, idx+1)
		c.MakeDefault = false
	default:
		return nil, errAddress
	}
	if c.MakeDefault && idx > 0 {
		chosen := book[idx]
		copy(book[1:idx+1], book[:idx])
		book[0] = chosen
	}
	_, err = tx.Exec(ctx, `INSERT INTO address_books(customer_id,region,entries) VALUES($1,$2,$3) ON CONFLICT(customer_id,region) DO UPDATE SET entries=excluded.entries`, a.ID, region, book)
	return book, err
}

func addresses(w http.ResponseWriter, r *http.Request) {
	a := current(r)
	if a.ID == "" {
		fail(w, 401, "login_required")
		return
	}
	region := r.URL.Query().Get("region")
	if region != "cn" && region != "us" {
		fail(w, 400, "Invalid region")
		return
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		fail(w, 503, "Unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var book []addressEntry
	if r.Method == "GET" {
		book, err = loadBook(tx, a, region)
	} else {
		var change addressChange
		if !input(w, r, &change) {
			return
		}
		if change.Action == "checkout" {
			fail(w, 400, "Invalid operation")
			return
		}
		book, err = updateBook(tx, a, region, change)
	}
	if errors.Is(err, errAddress) {
		fail(w, 409, "Invalid address")
		return
	}
	if err != nil || tx.Commit(ctx) != nil {
		fail(w, 503, "Unavailable")
		return
	}
	send(w, book)
}

func rememberShipping(tx pgx.Tx, owner string, d delivery) error {
	id, ok := strings.CutPrefix(owner, "account:")
	if !ok {
		return nil
	}
	_, err := updateBook(tx, customer{ID: id}, "cn", addressChange{Action: "checkout", Delivery: d})
	return err
}
