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
async function downloadMaterial(path) {
  const grant = await call(
    path + (path.includes("?") ? "&" : "?") + "external=1",
  );
  if (grant.method !== "GET" || !grant.url.startsWith("https://"))
    throw Error("Invalid grant");
  const header = {};
  for (const name of Object.keys(grant.headers || {}))
    header[name] = grant.headers[name].join(", ");
  return new Promise((resolve, reject) =>
    wx.downloadFile({
      url: grant.url,
      header,
      success: (r) =>
        r.statusCode === 200 ? resolve(r) : reject(Error("Expired grant")),
      fail: reject,
    }),
  );
}
const alertError = () =>
  wx.showToast({ title: "操作失败，请检查订单状态", icon: "none" });
Page({
  data: {
    stage: "",
    milestones: [
      "付款",
      "传图",
      "选图",
      "建模",
      "打印",
      "质检",
      "发货",
      "收货",
      "完成",
    ],
    style: "clay",
    aiIntro: false,
    engraving: "",
    sale: false,
    people: 1,
    products: [],
    edition: {},
    mono: "",
    percent: 50,
    order: {},
    email: "",
    video: "",
    viewer: false,
    pin: "",
    repeat: "",
    editing: false,
    locked: false,
    deleted: false,
  },
  async onLoad(q) {
    try {
      if (q.q) {
        const url = decodeURIComponent(q.q);
        if (!/^https:\/\/3d\.kuaxixing\.com\/v\/[a-f0-9]{24}$/.test(url))
          return;
        this.setData({ viewer: true });
        this.viewPath = "/v/" + url.split("/").pop();
        const v = await call(this.viewPath);
        this.setData({
          video: v.video || "",
          locked: !!v.locked,
          deleted: !!v.deleted,
          inactive: !!v.inactive,
          retired: !!v.retired,
        });
        return;
      }
      await this.catalog();
      this.refresh();
    } catch {
      alertError();
    }
  },
  async unlock() {
    if (this.data.unlocking) return;
    const password = this.data.pin;
    if (!/^[0-9]{6}$/.test(password))
      return wx.showToast({ title: "请输入 6 位数字", icon: "none" });
    this.setData({ unlocking: true, pin: "" });
    try {
      const v = await call(this.viewPath + "/unlock", { password });
      let video = v.video || "";
      if (v.ticket) {
        const download = await new Promise((resolve, reject) =>
          wx.downloadFile({
            url: v.video,
            header: { Authorization: "Bearer " + v.ticket },
            success: resolve,
            fail: reject,
          }),
        );
        if (download.statusCode !== 200) throw Error("expired");
        video = download.tempFilePath;
      }
      this.setData({ video, locked: false, deleted: !!v.deleted });
    } catch (e) {
      wx.showToast({
        title:
          e.message === "wrong_password"
            ? "密码不正确"
            : e.message === "try_later"
              ? "请 5 分钟后重试"
              : "暂时无法查看",
        icon: "none",
      });
    } finally {
      this.setData({ unlocking: false });
    }
  },
  togglePin() {
    this.setData({ editing: !this.data.editing, pin: "", repeat: "" });
  },
  async privacy(e) {
    const action = e.currentTarget.dataset.action;
    const password = this.data.pin;
    const remove = action === "delete";
    if (action === "set") {
      if (!/^[0-9]{6}$/.test(password) || password !== this.data.repeat)
        return wx.showToast({
          title: "请两次输入相同的 6 位数字",
          icon: "none",
        });
    } else {
      const result = await wx.showModal({
        title: remove ? "永久注销回忆空间？" : "取消查看密码？",
        content: remove
          ? "空间照片、草稿和短片将永久删除，无法恢复。收礼人失去管理权，扫码仅显示注销提示。摆件订单不受影响。"
          : "取消后持码人可直接观看已发布的短片。",
        confirmText: remove ? "永久注销" : "取消密码",
        confirmColor: "#983d2b",
      });
      if (!result.confirm) return;
    }
    try {
      await call(
        "/orders/" +
          this.data.order.id +
          (remove ? "/delete-space" : "/space-password"),
        remove
          ? { confirm: "DELETE" }
          : action === "set"
            ? { password }
            : { disable: true },
      );
      this.setData({ editing: false, pin: "", repeat: "" });
      await this.refresh();
      wx.showToast({ title: remove ? "空间已注销" : "设置已更新" });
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
    clearTimeout(this.letterTimer);
    this.letterRequest?.abort();
  },
  async catalog() {
    const c = await call("/catalog");
    const products = c.products || [];
    this.setData({
      sale: c.cn,
      remaining: c.remaining,
      support: c.support,
      products,
      edition: products[this.data.people - 1] || {},
    });
  },
  chooseEdition(e) {
    if (this.data.busy) return;
    const people = Number(e.currentTarget.dataset.people);
    this.setData({ people, edition: this.data.products[people - 1] });
  },
  async findOrders() {
    try {
      const { code } = await wx.login();
      const list = await call("/wechat/orders", { code });
      this.setData({ list });
      if (!list.length) wx.showToast({ title: "暂无订单", icon: "none" });
    } catch {
      alertError();
    }
  },
  async restoreOrder(e) {
    const id = e.currentTarget.dataset.id;
    const yes = await wx.showModal({
      title: "在本机管理这笔订单？",
      content:
        "此前的订单访问凭证和未接受的本人转交链接将失效。已转交的回忆空间仍由收礼人管理。",
    });
    if (!yes.confirm) return;
    try {
      const { code } = await wx.login();
      const o = await call("/wechat/orders", { id, code });
      wx.setStorageSync("id", o.id);
      wx.setStorageSync("key", o.key);
      wx.reLaunch({ url: "/pages/index/index" });
    } catch {
      alertError();
    }
  },
  shop() {
    wx.showModal({
      title: "返回商店",
      content: "可通过“我的微信订单”重新打开历史订单。",
      success: (r) => {
        if (!r.confirm) return;
        wx.removeStorageSync("id");
        wx.removeStorageSync("key");
        wx.reLaunch({ url: "/pages/index/index" });
      },
    });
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
      if (wx.getStorageSync("id") !== id) return;
      this.showDesign(
        order,
        this.data.order.preview === order.preview
          ? this.data.design?.preview
          : order.preview,
      );
      if (order.space && (order.space.deleted || !order.space.managed))
        this.setData({ video: "", draft: "", files: [] });
    } catch {
      alertError();
    }
  },
  chooseDesign(e) {
    if (this.data.busy) return;
    this.showDesign(this.data.order, e.currentTarget.dataset.key);
  },
  showDesign(order, requested) {
    const versions = order.versions || [];
    const index = versions.findIndex((v) => v.preview === requested);
    const design = versions[index] || order;
    const selected = design.preview;
    if (this.data.order.id !== order.id) {
      this.colors = {};
      this.pendingView = {};
    }
    if (this.data.design?.preview !== selected) {
      clearTimeout(this.letterTimer);
      this.letterRequest?.abort();
      this.setData({
        engraving: design.engraving || "",
        style: design.style || "clay",
        lettering: "",
        letterError: "",
        image: "",
        mono: "",
        percent: 50,
      });
    }
    this.setData({ order, stage: order.stage, design, version: index + 1 });
    if (!selected) return;
    if (!this.colors) this.colors = {};
    if (!this.pendingView) this.pendingView = {};
    const refreshColors = () => {
      const current = this.data.design.preview;
      this.setData({
        thumbnails: (this.data.order.versions || []).map(
          (v) => this.colors[v.preview] || "",
        ),
        image: this.colors[current] || "",
      });
    };
    const download = async (preview, view) => {
      const tag = preview + view;
      if (this.pendingView[tag]) return;
      const pending = this.pendingView;
      pending[tag] = true;
      try {
        const r = await downloadMaterial(
          "/files/" + preview + "?view=" + view + "&art=1",
        );
        if (this.data.order.id !== order.id || r.statusCode !== 200) return;
        if (view === "color") {
          this.colors[preview] = r.tempFilePath;
          refreshColors();
        } else if (this.data.design.preview === preview)
          this.setData({ mono: r.tempFilePath });
      } catch {
        alertError();
      } finally {
        delete pending[tag];
      }
    };
    refreshColors();
    for (const v of versions.length ? versions : [design]) {
      if (!this.colors[v.preview]) download(v.preview, "color");
    }
    if (design.monoState === "done" && !this.data.mono)
      download(selected, "mono");
  },
  change(e) {
    this.setData({ [e.currentTarget.dataset.k]: e.detail.value });
    if (e.currentTarget.dataset.k !== "engraving") return;
    const engraving = e.detail.value;
    clearTimeout(this.letterTimer);
    this.letterRequest?.abort();
    this.setData({ lettering: "", letterError: "" });
    if (!engraving.trim()) return;
    this.letterTimer = setTimeout(() => {
      this.letterRequest = wx.request({
        url: base() + "/orders/" + this.data.order.id + "/lettering",
        method: "POST",
        data: { engraving },
        responseType: "arraybuffer",
        header: { Authorization: "Bearer " + key() },
        success: (r) => {
          if (this.data.engraving !== engraving) return;
          if (r.statusCode === 200)
            this.setData({
              lettering:
                "data:image/png;base64," + wx.arrayBufferToBase64(r.data),
            });
          else if (r.statusCode === 422)
            this.setData({
              letterError: "部分字符无法刻印，请改用常用汉字、英文字母或数字。",
            });
        },
      });
    }, 480);
  },
  notify() {
    call("/waitlist", { email: this.data.email, people: this.data.people })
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
                people: this.data.people,
                sku: this.data.edition.sku,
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
              this.setData({
                order: { ...o, progress: { title: "等待付款", completed: 0 } },
                stage: "pending",
              });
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
    if (this.data.letterError && e.currentTarget.dataset.kind !== "memory")
      return wx.showToast({ title: this.data.letterError, icon: "none" });
    const memory = e.currentTarget.dataset.kind === "memory",
      id = this.data.order.id;
    wx.chooseMedia({
      count: memory
        ? 15
        : this.data.order.people > 1
          ? this.data.order.people
          : 3,
      mediaType: ["image"],
      success: async (r) => {
        try {
          if (memory && r.tempFiles.length < 5)
            return wx.showToast({ title: "请至少选择五张", icon: "none" });
          const n = this.data.order.people;
          if (
            !memory &&
            n > 1 &&
            r.tempFiles.length !== 1 &&
            r.tempFiles.length !== n
          )
            return wx.showToast({
              title: "请选择一张合照或每人一张",
              icon: "none",
            });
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
            {
              photos,
              style: this.data.style,
              engraving: this.data.engraving,
              aiIntro: memory && this.data.aiIntro,
            },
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
  compare(e) {
    this.setData({ percent: e.detail.value });
  },
  async whitePreview() {
    if (this.data.busy) return;
    this.setData({ busy: true });
    try {
      const { id } = this.data.order;
      const { preview } = this.data.design;
      await call("/orders/" + id + "/white-preview", { preview });
      await this.refresh();
    } catch {
      alertError();
    } finally {
      this.setData({ busy: false });
    }
  },
  async retryPreview() {
    if (this.data.busy) return;
    this.setData({ busy: true });
    try {
      const order = this.data.order;
      await call("/orders/" + order.id + "/retry-preview", {
        retryPreview: order.retryPreview,
      });
      await this.refresh();
    } catch {
      alertError();
    } finally {
      this.setData({ busy: false });
    }
  },
  async confirmDelivery() {
    if (this.data.busy) return;
    const { id, stage } = this.data.order;
    if (!["shipped", "received"].includes(stage)) return;
    const receive = stage === "shipped";
    this.setData({ busy: true });
    try {
      const response = await wx.showModal({
        title: receive ? "确认收货" : "完成订单",
        content: receive
          ? "请确认已收到包裹。"
          : "请核对摆件与刻字，确认无误后完成订单。",
      });
      if (
        !response.confirm ||
        this.data.order.id !== id ||
        this.data.order.stage !== stage
      )
        return;
      await call("/orders/" + id + (receive ? "/receive" : "/complete"), {});
      await this.refresh();
    } catch {
      alertError();
    } finally {
      this.setData({ busy: false });
    }
  },
  async confirm() {
    if (this.data.busy || !this.data.image) return;
    const ref = this.data.design.preview,
      latest = this.data.order.preview;
    const name =
      this.data.order.versions?.length > 1
        ? "第 " + this.data.version + " 版"
        : "造型";
    const check = await wx.showModal({
      title: "确认" + name,
      content:
        "底座刻字 " +
        (this.data.design.engraving || "无") +
        "\n请确认镜头正对摆件、人数正确，人物姿势与原照相符。确认后将锁定生产。",
    });
    if (
      !check.confirm ||
      this.data.design.preview !== ref ||
      this.data.order.preview !== latest
    )
      return;
    this.setData({ busy: true });
    try {
      await call("/orders/" + this.data.order.id + "/confirm", {
        preview: ref,
        latestPreview: latest,
        cameraConfirmed: true,
      });
      await this.refresh();
    } catch {
      alertError();
    } finally {
      this.setData({ busy: false });
    }
  },
  async listFiles() {
    try {
      const data = await call("/spaces/" + this.data.order.id);
      this.setData({ files: data.files.filter((f) => f.kind !== "html") });
      if (!data.files.length)
        wx.showToast({ title: "尚无可下载文件", icon: "none" });
    } catch {
      alertError();
    }
  },
  async saveFile(e) {
    if (this.data.saving) return;
    const item = this.data.files[e.currentTarget.dataset.index];
    this.setData({ saving: true });
    try {
      const r = await downloadMaterial("/downloads/" + item.key);
      if (r.statusCode !== 200) throw Error();
      const save =
        item.kind === "video"
          ? wx.saveVideoToPhotosAlbum
          : wx.saveImageToPhotosAlbum;
      await new Promise((resolve, reject) =>
        save({ filePath: r.tempFilePath, success: resolve, fail: reject }),
      );
      wx.showToast({ title: "已保存到相册" });
    } catch {
      wx.showToast({ title: "保存失败，请检查相册权限", icon: "none" });
    } finally {
      this.setData({ saving: false });
    }
  },
  async film() {
    try {
      const id = this.data.order.id,
        d = await call("/spaces/" + id);
      if (d.failed && !d.draft)
        return wx.showToast({ title: "合成失败，请重试", icon: "none" });
      if (!d.draft || d.busy)
        return wx.showToast({ title: "短片尚未就绪", icon: "none" });
      const r = await downloadMaterial("/files/" + d.draft);
      this.setData({ video: r.tempFilePath, draft: d.draft });
    } catch {
      alertError();
    }
  },
  async transfer() {
    const yes = await wx.showModal({
      title: "转交回忆空间",
      content:
        "将复制一条 24 小时内有效的链接。请仅发送给收礼人，对方用浏览器打开后将接管短片管理权。",
    });
    if (!yes.confirm) return;
    try {
      const id = this.data.order.id;
      const v = await call("/spaces/" + id + "/transfer", {});
      wx.setClipboardData({
        data: "https://3d.kuaxixing.com/studio/" + id + "#accept=" + v.token,
      });
    } catch {
      alertError();
    }
  },
  async spaceAction(e) {
    try {
      await call(
        "/spaces/" + this.data.order.id + "/" + e.currentTarget.dataset.action,
        {},
      );
      wx.showToast({ title: "操作成功" });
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
