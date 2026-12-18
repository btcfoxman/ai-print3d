package main

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// The admin confirms a direct transfer. No amount, address, gateway proof or
// payment status is accepted from the browser.
func adminRecovery(w http.ResponseWriter, r *http.Request) {
	if !admin(r) {
		fail(w, 403, "无补单权限")
		return
	}
	var b struct{ Remark string }
	if !input(w, r, &b) {
		return
	}
	remark := strings.TrimSpace(b.Remark)
	if remark == "" || utf8.RuneCountInString(remark) > 200 || strings.IndexFunc(remark, unicode.IsControl) >= 0 {
		fail(w, 400, "请填写 1–200 字的单行补单备注")
		return
	}
	id := r.PathValue("id")
	var ref, stage, payment string
	var price int
	var ready bool
	err := db.QueryRow(ctx, `SELECT coalesce(checkout_id,''),stage,coalesce(payment_id,''),price,shipping IS NOT NULL
 FROM orders WHERE id=$1 AND provider='alipay' AND region='cn' AND currency='cny'`, id).Scan(&ref, &stage, &payment, &price, &ready)
	if err == pgx.ErrNoRows {
		fail(w, 404, "找不到该支付宝订单")
		return
	}
	if err != nil {
		fail(w, 503, "订单暂时不可用")
		return
	}
	if payment == "manual:"+id {
		send(w, M{"status": "already_paid"})
		return
	}
	if payment != "" || (stage != "pending" && stage != "expired") || ref == "" || price <= 0 || (stage == "pending" && !ready) {
		fail(w, 409, "仅可补录有关联收银台单号的未付款订单")
		return
	}
	// Check outside the transaction. bookPayment then locks and rechecks the row,
	// so a concurrent webhook cannot be overwritten by the manual confirmation.
	state, online := queryAlipay(id, ref)
	switch state {
	case "paid":
		if !settleVia(online, "alipay", ref) {
			fail(w, 409, "支付宝已收款，请核对原订单和转账记录")
			return
		}
		send(w, M{"status": "online"})
		return
	case "unpaid", "closed":
	case "mismatch":
		fail(w, 409, "收银台单号或金额不符，请核对后再操作")
		return
	default:
		fail(w, 503, "暂时无法确认支付宝状态，未补单，请稍后重试")
		return
	}
	transfer := receipt{id, "manual:" + id, "cny", "cn", price, nil}
	status := bookPayment(transfer, "alipay", ref, remark)
	if status == "full" {
		fail(w, 409, "原订单已关闭，今日生产名额已满，请明日补单")
		return
	}
	if status == "conflict" {
		fail(w, 409, "订单状态已变化或入账失败，请刷新后确认")
		return
	}
	send(w, M{"status": status})
}
