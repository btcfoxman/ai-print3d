package main

import (
	"encoding/json"
	"net/http"
)

func wechatOrders(w http.ResponseWriter, r *http.Request) {
	var b struct{ Code, ID string }
	if !input(w, r, &b) {
		return
	}
	payer := wechatLogin(b.Code)
	if payer == "" {
		fail(w, 401, "Sign in with WeChat again")
		return
	}
	buyer := hash(payer)
	if b.ID == "" {
		var orders json.RawMessage
		if db.QueryRow(ctx, `SELECT coalesce(jsonb_agg(t),'[]') FROM (
 SELECT id,stage,created,people FROM orders WHERE wx_buyer=$1 AND region='cn' AND stage<>'expired'
 ORDER BY created DESC LIMIT 50)t`, buyer).Scan(&orders) != nil {
			fail(w, 503, "Unavailable")
			return
		}
		send(w, orders)
		return
	}
	key := token(32)
	if !recoverOrder(b.ID, buyer, hash(key)) {
		fail(w, 403, "Order unavailable")
		return
	}
	send(w, M{"id": b.ID, "key": key})
}

// Rotate only the original purchaser's access. A gift recipient keeps their separate manager key.
func recoverOrder(id, buyer, newHash string) bool {
	tx, e := db.Begin(ctx)
	if e != nil {
		return false
	}
	defer tx.Rollback(ctx)
	var prev string
	if tx.QueryRow(ctx, `SELECT owner_hash FROM orders WHERE id=$1 AND wx_buyer=$2 AND region='cn' AND stage<>'expired' FOR UPDATE`, id, buyer).Scan(&prev) != nil {
		return false
	}
	if _, e = tx.Exec(ctx, "UPDATE orders SET owner_hash=$2 WHERE id=$1", id, newHash); e != nil {
		return false
	}
	if _, e = tx.Exec(ctx, "UPDATE spaces SET manager_hash=$2,transfer_hash=null WHERE id=$1 AND manager_hash=$3", id, newHash, prev); e != nil {
		return false
	}
	return event(tx, id, "wechat_recovery") == nil && tx.Commit(ctx) == nil
}
