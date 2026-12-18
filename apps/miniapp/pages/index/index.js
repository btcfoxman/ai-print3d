const base = () => getApp().globalData.api;
const key = () => wx.getStorageSync("key");
const call = (path, data) =>
  new Promise((resolve, reject) =>
    wx.request({
      url: base() + path,
      method: data ? "POST" : "GET",
      data,
      header: { Authorization: "Bearer " + key() },
      success: (r) =>
        r.statusCode < 300 ? resolve(r.data) : reject(Error(r.data.error)),
      fail: reject,
    }),
  );
const alertError = () =>
  wx.showToast({ title: "操作失败，请检查订单状态", icon: "none" });
Page({
  data: {
    stage: "",
    style: "clay",
    engraving: "",
    sale: false,
    order: {},
    email: "",
    video: "",
    viewer: false,
  },
  async onLoad(q) {
    try {
      if (q.q) {
        const url = decodeURIComponent(q.q);
        if (!/^https:\/\/3d\.kuaxixing\.com\/v\/[a-f0-9]{24}$/.test(url))
          return;
        this.setData({ viewer: true });
        const v = await call("/v/" + url.split("/").pop());
        this.setData({ video: v.video });
        return;
      }
      await this.catalog();
      this.refresh();
    } catch {
      alertError();
    }
  },
  onShow() {
    this.timer = setInterval(() => this.refresh(), 10000);
  },
  onHide() {
    clearInterval(this.timer);
  },
  onUnload() {
    clearInterval(this.timer);
  },
  async catalog() {
    const c = await call("/catalog");
    this.setData({ sale: c.cn, remaining: c.remaining, support: c.support });
  },
  async closeCheckout() {
    try {
      await call("/orders/" + this.data.order.id + "/close-checkout", {});
      await this.refresh();
    } catch {
      wx.showToast({ title: "请稍后核对支付状态", icon: "none" });
    }
  },
  async cancelOrder() {
    const yes = await wx.showModal({
      title: "申请取消订单",
      content: "提交后将停止制作，等待人工核对并处理退款。",
    });
    if (!yes.confirm) return;
    try {
      await call("/orders/" + this.data.order.id + "/cancel", {});
      await this.refresh();
    } catch {
      alertError();
    }
  },
  async refresh() {
    const id = wx.getStorageSync("id");
    if (this.data.viewer) return;
    if (!id) return this.catalog().catch(() => {});
    try {
      const order = await call("/orders/" + id);
      if (order.stage === "expired") {
        wx.removeStorageSync("id");
        wx.removeStorageSync("key");
        this.setData({ stage: "", order: {} });
        await this.catalog();
        wx.showToast({ title: "未支付订单已关闭", icon: "none" });
        return;
      }
      this.setData({ order, stage: order.stage });
      if (order.preview && order.preview !== this.preview) {
        this.preview = order.preview;
        wx.downloadFile({
          url: base() + "/files/" + order.preview,
          header: { Authorization: "Bearer " + key() },
          success: (r) => this.setData({ image: r.tempFilePath }),
        });
      }
    } catch {
      alertError();
    }
  },
  change(e) {
    this.setData({ [e.currentTarget.dataset.k]: e.detail.value });
  },
  notify() {
    call("/waitlist", { email: this.data.email })
      .then(() => wx.showToast({ title: "已登记" }))
      .catch(alertError);
  },
  buy() {
    if (this.data.busy) return;
    this.setData({ busy: true });
    const done = () => this.setData({ busy: false });
    wx.chooseAddress({
      fail: done,
      success: (a) =>
        wx.login({
          fail: done,
          success: async (l) => {
            try {
              const o = await call("/orders", {
                region: "cn",
                code: l.code,
                shipping: [
                  a.userName,
                  a.telNumber,
                  a.provinceName,
                  a.cityName,
                  a.countyName,
                  a.detailInfo,
                ].join(" "),
              });
              wx.setStorageSync("id", o.id);
              wx.setStorageSync("key", o.key);
              this.setData({ order: o, stage: "pending" });
              wx.requestPayment({
                ...o.wx,
                complete: () => {
                  done();
                  this.refresh();
                },
              });
            } catch {
              done();
              this.catalog().catch(() => {});
              alertError();
            }
          },
        }),
    });
  },
  upload(e) {
    const memory = e.currentTarget.dataset.kind === "memory",
      id = this.data.order.id;
    wx.chooseMedia({
      count: memory ? 15 : 3,
      mediaType: ["image"],
      success: async (r) => {
        try {
          if (memory && r.tempFiles.length < 5)
            return wx.showToast({ title: "请至少选择五张", icon: "none" });
          const photos = [];
          wx.showLoading({ title: "正在上传" });
          for (const x of r.tempFiles)
            photos.push(
              await new Promise((ok, no) =>
                wx.uploadFile({
                  url:
                    base() +
                    "/uploads/" +
                    id +
                    "?kind=" +
                    (memory ? "memory" : "photo"),
                  filePath: x.tempFilePath,
                  name: "file",
                  header: { Authorization: "Bearer " + key() },
                  success: (v) =>
                    v.statusCode === 200 ? ok(JSON.parse(v.data).key) : no(),
                  fail: no,
                }),
              ),
            );
          await call(
            memory
              ? "/spaces/" + id + "/videos"
              : "/orders/" + id + "/previews",
            { photos, style: this.data.style, engraving: this.data.engraving },
          );
          await this.refresh();
          wx.showToast({ title: "已提交" });
        } catch {
          alertError();
        } finally {
          wx.hideLoading();
        }
      },
    });
  },
  async confirm() {
    try {
      await call("/orders/" + this.data.order.id + "/confirm", {
        preview: this.data.order.preview,
      });
      this.refresh();
    } catch {
      alertError();
    }
  },
  async film() {
    try {
      const id = this.data.order.id,
        d = await call("/spaces/" + id);
      if (!d.draft || d.busy)
        return wx.showToast({ title: "短片尚未就绪", icon: "none" });
      wx.downloadFile({
        url: base() + "/files/" + d.draft,
        header: { Authorization: "Bearer " + key() },
        success: (r) => this.setData({ video: r.tempFilePath, draft: d.draft }),
      });
    } catch {
      alertError();
    }
  },
  publish() {
    call("/spaces/" + this.data.order.id + "/publish", {
      preview: this.data.draft,
    })
      .then(() => wx.showToast({ title: "发布成功" }))
      .catch(alertError);
  },
});
