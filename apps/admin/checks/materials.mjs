// Smoke test against the built admin with synthetic order data and no backend.
import { chromium } from "playwright";
import assert from "node:assert/strict";
import { readFile, mkdir } from "node:fs/promises";
import { preview } from "vite";
import { Mesh, TorusKnotGeometry } from "three";
import { STLExporter } from "three/addons/exporters/STLExporter.js";

const server = await preview({
  base: "/admin/",
  preview: { host: "127.0.0.1", port: 4189, strictPort: true },
});
const browser = await chromium.launch({
  channel: "chrome",
  args: ["--enable-unsafe-swiftshader"],
});
const dir = "../../output/playwright";
await mkdir(dir, { recursive: true });
const created = "2026-11-01T12:30:00Z";
const id = "sample-order-001";
const history = {
  stage: "review",
  nodeConfigured: true,
  autoBase: true,
  original: "photo.jpg",
  tasks: [],
  usage: [
    {
      id: "api:1",
      job: 1,
      kind: "image",
      step: "preview",
      output: 1,
      amount: 0.080001,
      currency: "💎",
      basis: "ledger",
      started: created,
    },
    {
      id: "api:2",
      job: 4,
      kind: "model",
      step: "model",
      output: 1,
      amount: 6.5,
      currency: "💎",
      basis: "ledger",
      started: created,
    },
    {
      id: "api:3",
      job: 2,
      kind: "image",
      step: "mono",
      output: 1,
      amount: 6.752585,
      currency: "CNY",
      basis: "response",
      started: created,
    },
    {
      id: "pc:a",
      job: -92,
      step: "refine",
      kind: "text",
      round: 1,
      tokens: 1100,
      amount: 0.0021,
      basis: "estimate",
      currency: "CNY",
      engine: "vision",
      split: { input: 800, read: 200, write: 50, output: 50 },
      started: created,
    },
  ],
  revision: 0,
  grid: "model_grid.jpg",
  refined: null,
  slice: null,
  people: 3,
  created,
  style: "clay",
  engraving: "星光",
  paid: true,
  confirmed: true,
  preview: "preview.jpg",
  model: "model.stl",
  white: "mono.jpg",
  directions: ["back"],
  size: [120, 155, 75],
  files: [
    "photo.jpg",
    "preview.jpg",
    "mono.jpg",
    "model_grid.jpg",
    "model.stl",
    "video.mp4",
    "audio.wav",
    "html.html",
  ]
    .map((key) => ({ kind: key.split(".")[0], key, created, storage: "s3" }))
    .concat(
      ["front", "back", "left", "right", "top", "bottom"].map((side) => ({
        side,
        key: side + ".jpg",
        kind: "model_view",
        created,
      })),
    ),
  events: [{ action: "confirm", created }],
  space: "draft",
  spaceDownloads: 3,
  spaceLocked: true,
  jobs: ["preview", "mono", "model_grid", "model"].map((kind, i) => ({
    kind,
    id: i + 1,
    state: "done",
    updated: created,
    photos: i ? [] : ["photo.jpg"],
    views: i === 3 ? ["back.jpg"] : [],
    preview: "preview.jpg",
    result: ["preview.jpg", "mono.jpg", "model_grid.jpg", "model.stl"][i],
    style: "clay",
    engraving: "星光",
  })),
};
const picture = await readFile("../../server/testdata/family.jpg");
const stl = new STLExporter().parse(new Mesh(new TorusKnotGeometry()));
const wav = await readFile("/tmp/sample.wav");
const mp4 = await readFile("/tmp/sample.mp4");
try {
  for (const width of [1440, 390]) {
    const page = await browser.newPage({ viewport: { width, height: 880 } });
    const errors = [];
    let details = structuredClone(history),
      requests = 0;
    const requirements = {
      geometry_quality: "detailed",
      texture_quality: "detailed",
      smoothness: "smooth",
      texture: false,
    };
    const task = {
      id: 32,
      kind: "model",
      oid: id,
      state: "failed",
      model: "sd3d-3.0",
      model_ready: true,
      provider: "aiid",
      updated: created,
      created,
      count: 1,
      request_id: "req-32",
      failure: "下载中断",
      retry_count: 0,
      directions: ["back"],
      requirements,
    };
    const presets = {
      preview: {
        prompt: "Show {{style}}",
        system: "Soft light",
        resolution: "1k",
        edge: 1792,
        ratio: "auto",
      },
    };
    let savedPreset, saved3D;
    page.on("pageerror", (err) => {
      errors.push(err.message);
      console.log(err.message);
    });
    page.setDefaultTimeout(8000);
    await page.addInitScript(() => {
      sessionStorage.setItem("adminKey", "fixture");
      // Hold the first model halfway through a real cross-origin GET.
      const original = window.fetch;
      let held = false;
      window.fetch = async (...args) => {
        const r = await original(...args);
        if (held || !r.url.endsWith("/fixture.stl")) return r;
        held = true;
        const bytes = new Uint8Array(await r.arrayBuffer());
        const half = Math.ceil(bytes.length / 2);
        return new Response(new ReadableStream({
          async start(controller) {
            controller.enqueue(bytes.slice(0, 100));
            await new Promise((resolve) => setTimeout(resolve, 650));
            controller.enqueue(bytes.slice(100, half));
            await new Promise((resolve) => { window.finishModel = resolve; });
            controller.enqueue(bytes.slice(half));
            controller.close();
          },
        }));
      };
    });
    await page.route("**/ws/**", (r) => r.abort());
    const acceptedParts = new Map();
    let simulatedFailure = false;
    let refineReads = 0;
    await page.route("https://objects.example/**", (r) => {
      assert.equal(r.request().headers().authorization, undefined);
      assert.equal(r.request().headers().cookie, undefined);
      if (r.request().method() === "PUT") {
        const key = new URL(r.request().url()).pathname;
        assert.equal(r.request().headers().referer, undefined);
        assert.equal(r.request().headers()["content-type"], "application/octet-stream");
        if (!simulatedFailure) {
          simulatedFailure = true;
          return r.fulfill({status: 503, headers: {"Access-Control-Allow-Origin":"*"}});
        }
        acceptedParts.set(key, r.request().postDataBuffer().length);
        return r.fulfill({ headers: {
          "Access-Control-Allow-Origin": "*",
          "Access-Control-Expose-Headers": "ETag",
          ETag: '"signed-part"',
        }});
      }
      if (r.request().url().includes("blocked.stl")) {
        return r.fulfill({
          headers: { "Access-Control-Allow-Origin": "https://other.example" },
          contentType: "application/octet-stream",
          body: stl,
        });
      }
      return r.fulfill({
        headers: { "Access-Control-Allow-Origin": "*" },
        contentType: "model/stl",
        body: stl,
      });
    });
    await page.route("**/api/v1/**", (r) => {
      const url = new URL(r.request().url()).pathname;
      const step = url.split("/").at(url.includes("/production/") ? -2 : -1);
      const actions = {
        approve: "refining",
        "approve-refine": "slicing",
        "approve-slice": "queued",
        print: "printing",
        reprint: "queued",
        model: "modeling",
        model_grid: "modeling",
      };
      if (
        r.request().method() === "POST" &&
        step !== "retry" &&
        url.includes("/orders/" + id + "/")
      ) {
        if (step === "bind-qr" || step === "ship") {
          const body = r.request().postDataJSON();
          assert.equal(body.revision,details.revision);
          assert.equal(body.code, "https://fixture.example/v/sample");
          if(step === "bind-qr") {
            assert.equal(body.cost, 1300);
            details.sticker.phase="used";
            details.stage="packing";
          } else {
            assert.equal(body.tracking,"track-fixture");
            details.stage="shipped";
          }
          details.revision++;
          return r.fulfill({json:{ok:true}});
        }
        if (step === "print-station") {
          const body = r.request().postDataJSON();
          assert.deepEqual(body, {
            station: "bbbbbbbbbb", revision: details.revision, key: details.slice, confirmed: true,
          });
          details.printJob = { state: "assigned", station: body.station, online: true, updated: created };
          details.revision++;
          return r.fulfill({ json: {} });
        }
        if (url.includes("/node/")) {
          const body = r.request().postDataJSON();
          assert.equal(body.revision, details.revision);
          details.revision++;
          if (step === "cancel") details.tasks[0].state = "cancelled";
          else {
            assert.equal(Object.hasOwn(body, "cut"), false);
            assert.equal(body.instruction, "修补孔洞");
            assert.deepEqual(body.refs, ["preview", "mono"]);
            assert.equal(body.input, details.refined ? "refined" : "model");
            assert.equal(body.continuing, false);
            assert.equal(body.inspection, "refine");
            details.tasks.unshift({
              id: details.refined ? 93 : 91,
              source: body.input === "refined" ? details.refined : details.model,
              state: "queued",
              step,
              revision: details.revision,
              updated: created,
              instruction: body.instruction,
              cut: null,
            });
          }
          return r.fulfill({ json: {} });
        }
        if (url.includes("/production/")) {
          const body = r.request().postDataJSON();
          assert.match(body.upload, /^[0-9a-f]{32}$/);
          assert.equal(body.revision, details.revision);
          assert.equal(r.request().headers().authorization, "Bearer fixture");
          assert.ok(r.request().postDataBuffer().length < 1024);
          if (url.endsWith("/part")) {
            return r.fulfill({json:{
              url:"https://objects.example/" + body.upload + "/" + body.part,
              method:"PUT",
              size: Math.min(8<<20, body.size - (body.part-1)*(8<<20)),
              headers:{"Content-Type":["application/octet-stream"]},
            }});
          }
          assert.ok(url.endsWith("/complete"));
          assert.equal(body.tags.length, Math.ceil(body.size / (8<<20)));
          let total = 0;
          body.tags.forEach((tag, index) => {
            assert.equal(tag, '"signed-part"');
            total += acceptedParts.get("/" + body.upload + "/" + (index + 1));
          });
          assert.equal(total, body.size);
          const key = step + details.revision + "." + body.ext;
          details.files.push({
            kind: step,
            key,
            created,
            source:
              step === "model"
                ? details.white
                : step === "refine"
                  ? details.model
                  : details.refined,
          });
          if (step === "model") {
            details.model = key;
            details.refined = details.slice = null;
            details.stage = "review";
          } else if (step === "refine") {
            details.refined = key;
            details.refinedByNode = body.ext === "stl";
            if (details.refinedByNode) details.tasks.unshift({
              ...details.tasks[0],
              id: 92,
              state: "done",
              result: key,
              inspection: "refine",
              rounds: [
                { round: 1, decision: "accept", count: 3, vertices: 400 },
              ],
              bestRound: 1,
              roundLimit: 10,
              tokenLimit: 0,
              report: {
                limit: 1,
                dimensions: [124, 101, 135],
                solid: true,
                watertight: true,
                bodies: 1,
                opened: 0,
                nonmanifold: 0,
                crossings: 0,
                flat: true,
                contact: 5400,
                overhang: 12.7,
                minimum: 0.68,
                percent: 0.18,
                thin: 108,
                valid: 60000,
                samples: 60000,
                blocked: false,
                markers: [[0, 0, 0, 0.68]],
                changed: 342,
                before: 0.36,
              },
              message: "底座已加大，请审核 124×101×12 mm（不含凸字）",
            });
            details.slice = null;
            details.stage = "refine_review";
          } else {
            details.slice = key;
            details.stage = "slice_review";
          }
          details.revision++;
          return r.fulfill({ json: { key, offset: body.size, storage: "s3" } });
        }
        assert.equal(r.request().postDataJSON().revision, details.revision);
        if (step === "reprint")
          assert.equal(r.request().postDataJSON().bedCleared, true);
        assert.ok(actions[step]);
        details.stage = actions[step];
        details.revision++;
        return r.fulfill({ json: {} });
      }
      if (url.endsWith("/admin/s3c")) {
        const b =
          r.request().method() === "POST" ? r.request().postDataJSON() : {};
        return r.fulfill({
          json: {
            endpoint: "https://fixture.example.org",
            bucket: "assets",
            prefix: "ai-print3d/",
            releases: "ai-print3d/node-versions/",
            objects: 24,
            pending: 1,
            versions: 3,
            configured: true,
            minutes: b.minutes || 15,
          },
        });
      }
      if (url.endsWith("/admin/node/prices")) {
        const prices =
          r.request().method() === "POST" ? [r.request().postDataJSON()] : [];
        if (prices.length)
          assert.deepEqual(prices[0].rates, {
            input: 2,
            output: 5,
            read: 0.5,
            write: 3,
          });
        return r.fulfill({ json: { models: ["vision"], prices } });
      }
      if (url.endsWith("/admin/node/policy"))
        return r.fulfill({
          json:
            r.request().method() === "POST"
              ? r.request().postDataJSON()
              : { rounds: 10, tokens: 0 },
        });
      if (url.endsWith("/admin/node/versions")) {
        const pin =
          r.request().method() === "POST" ? r.request().postDataJSON().pin : "";
        return r.fulfill({
          json: {
            pin,
            active: pin || "1.0.23",
            versions: [23, 22].map((n) => ({
              version: "1.0." + n,
              revision: "abcdef12345",
              published: 1798041600,
              size: 64000000,
              installs: 2,
              online: n === 23 ? 1 : 0,
              tasks: 6,
            })),
          },
        });
      }
      if (url.endsWith("/admin/node/logs"))
        return r.fulfill({
          json: [
            {
              seq: 7,
              task: 91,
              step: "refine",
              oid: id,
              kind: "ai",
              title: "POST /chat/completions",
              status: 200,
              elapsed: 1350,
              logged_at: created,
              received_at: created,
              request: '{"model":"fixture"}',
              result: '{"pedestal":"remove"}',
            },
          ],
        });
      if (url.endsWith("/admin/qr"))
        return r.fulfill({json:{
          total: 3, stats:{all:3,new:1,making:1,available:1,assigned:1,missing:1,used:0,void:0},
          rows:[
            {id:1,batch:1,phase:"new",updated:created},
            {id:2,batch:1,phase:"making",oid:id,eta:"2027-01-05",updated:created},
            {id:3,batch:1,phase:"ready",location:"A01 · 02 号盒",updated:created},
          ],
        }});
      if (url.endsWith("/admin/qr/receive")) {
        const body = r.request().postDataJSON();
        assert.deepEqual(body.ids,[1]);
        assert.equal(body.location,"A03");
        return r.fulfill({json:{ok:true,count:1}});
      }
      if (url.endsWith("/orders"))
        return r.fulfill({
          json: {
            orders: [{ ...history, id, currency: "cny", price: 15900,
              downloads: details.space === "missing" ? null : details.spaceDownloads,
              space_deleted: details.space === "deleted" }],
            jobs: [],
          },
        });
      if (url.endsWith("/launch"))
        return r.fulfill({ json: { sales: true, remaining: 2 } });
      if (url.endsWith("/admin/ai/jobs"))
        return r.fulfill({ json: { total: 1, records: [task] } });
      if (url.endsWith("/admin/ai/logs")) {
        assert.ok(
          [null, "32", "0"].includes(
            new URL(r.request().url()).searchParams.get("job"),
          ),
        );
        return r.fulfill({
          json: {
            total: 1,
            records: [
              {
                id: 18,
                job_id: 32,
                oid: id,
                operation: "模型下载",
                started: created,
                model: task.model,
                host: "files.example",
                method: "GET",
                endpoint: "/{model_url}",
                options: "GLB · 请求 2 次",
                http_status: 206,
                elapsed_ms: 5602,
                request_id: task.request_id,
                error_code: "",
                failure: task.failure,
              },
            ],
          },
        });
      }
      if (url.endsWith("/admin/ai/presets")) {
        if (
          r.request().method() === "POST" &&
          r.request().postDataJSON().preview
        )
          return r.fulfill({ json: { prompt: "Hello clay" } });
        if (r.request().method() === "POST")
          savedPreset = r.request().postDataJSON();
        return r.fulfill({
          json: {
            presets: savedPreset ? { preview: savedPreset.preset } : presets,
            defaults: presets,
          },
        });
      }
      if (url.endsWith("/admin/model") && r.request().method() === "POST")
        saved3D = r.request().postDataJSON();
      if (url.endsWith("/admin/model"))
        return r.fulfill({
          json: {
            configured: true,
            profiles: { "sd3d-3.0": requirements, "tripo-p2": requirements },
            model: "sd3d-3.0",
            base: "https://api.aiid.edu.kg",
            directions: ["back", "left", "right", "top", "bottom"],
            requirements,
          },
        });
      if (url.endsWith("/downloads/video.mp4")) details.spaceDownloads++;
      if (url.endsWith("/materials")) return r.fulfill({ json: details });
      if (
        url.endsWith("/admin/orders/" + id + "/jobs/30/retry") &&
        r.request().method() === "POST"
      ) {
        requests++;
        const job = details.jobs.at(-1);
        job.retryMode = null;
        details.jobs.push({
          ...job,
          id: 31,
          retryOf: 30,
          retries: 0,
          state: "queued",
          failure: "",
        });
        details.stage = "modeling";
        return r.fulfill({ json: { id: 31, resume: false } });
      }
      if (url.endsWith(".jpg"))
        return r.fulfill({ contentType: "image/jpeg", body: picture });
      if (url.endsWith(".html"))
        return r.fulfill({
          contentType: "text/plain",
          body: "<script>throw Error('unsafe')</script>",
        });
      if (url.endsWith(".stl")) {
        assert.equal(
          new URL(r.request().url()).searchParams.get("external"),
          "1",
        );
        const refined = url.endsWith("/" + details.refined);
        if (refined && ++refineReads === 1)
          return r.fulfill({ status: 503, json: { error: "private diagnostics" } });
        return r.fulfill({
          headers: { "X-Print3D-Grant": "1" },
          json: {
            method: "GET",
            url: refined && refineReads === 2
              ? "https://objects.example/blocked.stl?private=fixture"
              : "https://objects.example/fixture.stl",
            expires_at: new Date(Date.now() + 300000).toISOString(),
            size: Buffer.byteLength(stl),
            headers: {},
          },
        });
      }
      if (url.endsWith(".wav"))
        return r.fulfill({ contentType: "audio/wav", body: wav });
      if (url.endsWith(".mp4"))
        return r.fulfill({ contentType: "video/mp4", body: mp4 });
      errors.push(url);
      return r.abort();
    });
    try {
      await page.goto("http://127.0.0.1:4189/admin/");
      const top = page.getByRole("navigation", { name: "生产管理" });
      await top.getByText("AI任务与日志").waitFor();
      await page.locator(".order-steps").waitFor();
      assert.equal(await top.getByText(/开售管理|AI 调用日志/).count(), 0);
      assert.equal(await page.locator(".order-table tbody button").count(), 2);
      await page.screenshot({ path: dir + "/orders-" + width + ".png" });
      const manage = page.getByRole("button", {name:"空间管理", exact:true});
      details.files.push({key:"memory.jpg",kind:"memory",storage:"s3",created});
      details.jobs.push({kind:"video",id:53,state:"failed",photos:["memory.jpg"],updated:created,
        retries:3,retryMode:"restart",failure:"合成失败，请重新提交"});
      await manage.click();
      const space = page.getByRole("dialog",{name:"空间管理"});
      await space.getByText("有草稿").waitFor();
      await space.getByText("已设查看密码").waitFor();
      await space.getByText("累计下载 3 次").waitFor();
      assert.equal(await space.locator("#mat-model,nav").count(),0);
      await space.getByText("播放音频").click();
      await space.getByText("播放视频").click();
      await page.waitForFunction(() =>
        ["audio", "video"].every(
          (tag) => document.querySelector(".space-scroll " + tag)?.readyState >= 2,
        ),
      );
      await space.getByText("查看文本").click();
      await space.locator("pre").getByText(/<script>/).waitFor();
      await space.getByRole("button",{name:"放大回忆素材"}).waitFor();
      assert.ok(await space.locator(".mat-scroll").evaluate(el=>el.scrollWidth<=el.clientWidth+1));
      await page.screenshot({path:dir+"/space-"+width+".png"});
      await space.getByRole("button",{name:/下载历史短片/}).click();
      await space.getByText("累计下载 4 次").waitFor();
      await space.getByRole("button",{name:/合成任务/}).click();
      await space.getByRole("button",{name:/短片合成 #53/}).click();
      await space.getByText("手动重试",{exact:true}).waitFor();
      await space.getByRole("link",{name:"AI 任务 #53"}).waitFor();
      await space.getByLabel("关闭空间管理").click();
      await space.waitFor({state:"hidden"});
      details=structuredClone(history);
      await top.getByText("二维码管理").click();
      await page.getByLabel("选择 A000001").check();
      await page.screenshot({path: dir + "/qr-stock-" + width + ".png"});
      await page.getByRole("button",{name:"验收入库",exact:true}).click();
      const inventory = page.getByRole("dialog",{name:"贴片操作"});
      await inventory.getByLabel("验收合格，存放库位").fill("A03");
      await inventory.getByText("确认验收入库").click();
      await page.getByText("验收入库已完成 · 1 枚").waitFor();
      await page.getByLabel("选择 A000003").check();
      assert.ok(await page.getByRole("button",{name:"导出印刷包"}).isDisabled());
      await top.getByText("系统配置").click();
      await page.getByRole("heading", { name: "生产 PC 节点" }).waitFor();
      await page.getByText("跟随最新 · v1.0.23").waitFor();
      assert.equal(
        await page.getByLabel("每次精修最多轮数").inputValue(),
        "10",
      );
      await page.getByLabel("Token 限额（0 不限）").fill("13000");
      await page.getByText("保存精修策略").click();
      await page.getByText("已保存，新派发的精修任务生效").waitFor();
      await page.getByLabel("适用模型").selectOption("vision");
      for (const [label, v] of [
        ["输入", 2],
        ["输出", 5],
        ["缓存读取", 0.5],
        ["缓存创建", 3],
      ])
        await page.getByLabel(label, { exact: true }).fill(String(v));
      await page.getByText("保存估耗单价").click();
      await page.getByText("已更新估耗单价").waitFor();
      await page.screenshot({ path: dir + "/prices-" + width + ".png" });
      page.once("dialog", (d) => d.accept());
      await page.getByRole("button", { name: "固定版本" }).last().click();
      await page.getByText("已固定 · v1.0.22").waitFor();
      await page.screenshot({
        path: dir + "/system-" + width + ".png",
        fullPage: true,
      });
      page.once("dialog", (d) => d.accept());
      await page.getByRole("button", { name: "恢复自动更新" }).click();
      await page.getByText("跟随最新 · v1.0.23").waitFor();
      await page.getByRole("link", { name: "S3C存储配置" }).click();
      await page.getByText("ai-print3d/node-versions/").waitFor();
      await page.getByRole("button", { name: "测试读取权限" }).click();
      await page.getByText(/读取链接签发成功/).waitFor();
      await page.getByLabel("节点下载链接有效期").selectOption("30");
      await page.getByRole("button", { name: "验证并保存" }).click();
      await page.getByText(/配置已保存/).waitFor();
      await page.screenshot({
        path: dir + "/s3c-" + width + ".png",
        fullPage: true,
      });
      await page.getByRole("link", { name: "开售管理" }).click();
      await page.getByText(/开售登记 ·/).waitFor();
      await top.getByText("AI任务与日志").click();
      await page.getByRole("table", { name: "AI 任务" }).waitFor();
      await page.getByRole("link", { name: "调用日志", exact: true }).click();
      await page.getByRole("table", { name: "AI 调用日志" }).waitFor();
      await page.getByRole("link", { name: "PC 节点日志" }).click();
      await page.getByLabel("日志类型").selectOption("ai");
      await page.getByRole("link", { name: "精修 #91" }).click();
      await page.getByRole("link", { name: "清除任务筛选" }).waitFor();
      await page.getByRole("button", { name: "查看记录 7" }).click();
      const logDetail = page.getByRole("dialog", { name: "节点日志详情" });
      await logDetail.getByText(/pedestal/).waitFor();
      await logDetail.getByText(/fixture/).waitFor();
      await page.screenshot({ path: dir + "/pc-log-" + width + ".png" });
      await page.keyboard.press("Escape");
      await logDetail.waitFor({ state: "hidden" });
      await top.getByText("订单履约").click();
      await page.getByRole("button", { name: "订单步骤", exact: true }).click();
      const dlg = page.getByRole("dialog");
      const jump = async (step) => {
        await dlg.locator('button[aria-controls="mat-' + step + '"]').click();
        await page.waitForFunction((step) => {
          const node = document.getElementById("mat-" + step);
          return (
            Math.abs(
              node.getBoundingClientRect().top -
                node.parentNode.getBoundingClientRect().top -
                12,
            ) < 2
          );
        }, step);
      };
      await dlg.getByText("定位当前").waitFor();
      await dlg.getByText("AI 用量", { exact: true }).click();
      const ledger = page.getByRole("dialog", { name: "订单 AI 用量" });
      await ledger.getByText("实耗 ¥13.34 · 估耗 ¥0.01").waitFor();
      await ledger.getByText("¥6.50", { exact: true }).waitFor();
      await ledger.getByText("¥0.09", { exact: true }).waitFor();
      assert.equal(await ledger.getByText(/💎/).count(), 0);
      await page.screenshot({ path: dir + "/usage-" + width + ".png" });
      await ledger.getByLabel("用量工序").selectOption("refine");
      assert.equal(await ledger.locator("tbody tr").count(), 1);
      await ledger.getByLabel("关闭用量").click();
      await ledger.waitFor({ state: "hidden" });
      assert.equal(
        await dlg.locator("nav .current").getAttribute("aria-controls"),
        "mat-model",
      );
      assert.equal(
        await dlg
          .locator("#mat-model")
          .getByText(/仅核对/)
          .count(),
        0,
      );
      await dlg.locator("#mat-model").getByText("查看 STL").click();
      const progress = dlg.getByRole("progressbar", { name: "模型下载进度" });
      await dlg.getByText(/预计剩余 .*秒/).waitFor();
      assert.equal(await progress.getAttribute("value"), "50");
      await page.screenshot({ path: dir + "/progress-" + width + ".png" });
      await page.evaluate(() => window.finishModel());
      await dlg.getByText(/拖动旋转/).waitFor();
      assert.equal(await progress.count(), 0);
      await page.screenshot({ path: dir + "/model-" + width + ".png" });
      await jump("preview");
      await dlg.locator("#mat-preview .mat-thumb").first().click();
      await page.locator(".mat-zoom:popover-open").waitFor();
      await page.keyboard.press("Escape");
      assert.ok(await dlg.isVisible());
      await jump("model_grid");
      await dlg
        .getByText(/正面小图/)
        .first()
        .waitFor();
      await page.waitForFunction(
        () =>
          document.querySelectorAll("#mat-model_grid .mat-thumb img").length ===
          8,
      );
      if (width === 1440)
        assert.ok(
          await dlg
            .locator("#mat-model_grid")
            .evaluate(
              (el) =>
                el.getBoundingClientRect().bottom <=
                el.parentNode.getBoundingClientRect().bottom,
            ),
        );
      await page.screenshot({ path: dir + "/grid-" + width + ".png" });
      assert.equal(await dlg.locator("#mat-video").count(), 0);
      assert.equal(await dlg.getByText("回忆空间").count(), 0);
      assert.equal(await dlg.locator("nav button").count(), 11);
      await dlg.getByText("定位当前").click();
      await page.waitForFunction(
        () =>
          document
            .querySelector('nav [aria-current="location"]')
            ?.getAttribute("aria-controls") === "mat-model",
      );
      const perform = async (label) => {
        page.once("dialog", (d) => d.accept());
        await dlg.getByRole("button", { name: label, exact: true }).click();
      };
      const upload = async (step, name) => {
        page.once("dialog", (d) => d.accept());
        await dlg.locator("#work-" + step).setInputFiles({
          name,
          mimeType: "application/octet-stream",
          buffer: step === "refine" ? Buffer.alloc((8<<20)+37, 5) : Buffer.from("sample"),
        });
      };
      await perform("审核通过");
      const dialogue = async (d) => {
        assert.equal(d.type(), "confirm");
        await d.accept();
      };
      page.on("dialog", dialogue);
      assert.equal(await dlg.getByLabel("真人原图").isChecked(), false);
      assert.equal(await dlg.getByLabel("确认彩图").isChecked(), true);
      await dlg.getByLabel("精修调整要求").fill("修补孔洞");
      await page.screenshot({ path: dir + "/refine-" + width + ".png" });
      await dlg.getByRole("button", { name: "PC 智能精修" }).click();
      await dlg.getByText(/PC #91.*待领取/).waitFor();
      await page.screenshot({ path: dir + "/node-" + width + ".png" });
      await dlg.getByRole("button", { name: "取消任务" }).click();
      await dlg.getByText(/PC #91.*已取消/).waitFor();
      page.off("dialog", dialogue);
      await upload("refine", "fixture.stl");
      await dlg
        .locator("#mat-refine")
        .getByRole("status")
        .filter({ hasText: "124×101×12" })
        .waitFor();
      await dlg
        .locator('.node-log-link[href="#node-logs/92"]')
        .waitFor({ state: "attached" });
      assert.equal(await dlg.locator("#mat-refine .warning").count(), 0);
      await dlg.locator("#mat-refine .pc-success").first().waitFor();
      await dlg.getByLabel(/当前精修成果（PC 回传/).check();
      assert.ok(await dlg.getByLabel("保留当前底座").isChecked());
      await dlg
        .locator("#mat-refine")
        .getByText("0.18%", { exact: true })
        .first()
        .waitFor();
      await dlg.getByText("仅检测当前模型").waitFor();
      await page.screenshot({ path: dir + "/pc-success-" + width + ".png" });
      await dlg
        .locator("#mat-refine .mat-pair > div:last-child")
        .getByText("查看 STL")
        .first()
        .click();
      const refinedStep = dlg.locator("#mat-refine");
      const retryRead = refinedStep.getByRole("button", { name: "重新获取并预览" });
      await refinedStep.getByText(/获取模型外链失败.*503/).waitFor();
      await retryRead.click();
      await refinedStep.getByText(/浏览器无法读取模型.*CORS/).waitFor();
      assert.doesNotMatch(await refinedStep.innerText(), /private|objects\.example/);
      await page.screenshot({ path: dir + "/cors-" + width + ".png" });
      await page.evaluate(() => {
        const click = HTMLAnchorElement.prototype.click;
        HTMLAnchorElement.prototype.click = function () {
          if (this.hostname !== "objects.example") return click.call(this);
          window.directDownload = [this.pathname, this.referrerPolicy, this.rel];
          HTMLAnchorElement.prototype.click = click;
        };
      });
      await refinedStep.getByRole("button", { name: "直接下载原件" }).click();
      assert.deepEqual(await page.evaluate(() => window.directDownload),
        ["/blocked.stl", "no-referrer", "noopener noreferrer"]);
      await retryRead.click();
      const toggle = dlg.getByRole("button", { name: /薄壁标记/ }).first();
      await toggle.click();
      assert.equal(await toggle.getAttribute("aria-pressed"), "false");
      await dlg.getByText("定位最薄点").first().click();
      await dlg.getByText("悬垂面 · 蓝色").first().click();
      await page.screenshot({ path: dir + "/inspection-" + width + ".png" });
      await perform("精修审核通过");
      await upload("slice", "print.gcode");
      await perform("切片审核通过");
      await perform("登记开打");
      await perform("重新打印");
      await dlg.getByText("登记开打", { exact: true }).waitFor();
      details.stations = ["aaaaaaaaaa", "bbbbbbbbbb"];
      details.printJob = {
        state: "returned", station: "aaaaaaaaaa", online: true, note: "设备维护", updated: created,
      };
      details.revision++;
      await dlg.getByRole("button", { name: "刷新订单步骤" }).click();
      await dlg.getByText(/设备维护/).waitFor();
      assert.equal(await dlg.getByText("登记开打", { exact: true }).count(), 0);
      await dlg.getByLabel("现场节点").selectOption("bbbbbbbbbb");
      await perform("重新分派");
      await dlg.getByText(/PC-bbbbbbbbbb.*待现场核对领取/).waitFor();
      await page.screenshot({ path: dir + "/station-" + width + ".png" });
      delete details.printJob;
      delete details.stations;
      await jump("refine");
      await upload("refine", "second.glb");
      const manual = dlg.getByLabel("当前精修成果（手动上传 · GLB）");
      await manual.waitFor();
      assert.ok(await manual.isChecked());
      assert.equal(await dlg.getByLabel("保留当前底座").count(), 0);
      await dlg.getByRole("radio", { name: "建模结果" }).check();
      assert.ok(!await manual.isChecked());
      await manual.check();
      await dlg.getByLabel("精修调整要求").fill("修补孔洞");
      await page.screenshot({ path: dir + "/manual-input-" + width + ".png" });
      page.once("dialog", async (d) => {
        assert.match(d.message(), /手动上传 · GLB.*重做底座/);
        await d.accept();
      });
      await dlg.getByRole("button", { name: "PC 智能精修" }).click();
      await dlg.getByText(/PC #93.*待领取/).waitFor();
      await perform("取消任务");
      await dlg.getByText(/PC #93.*已取消/).waitFor();
      await perform("精修审核通过");
      await dlg.getByText("上传切片", { exact: true }).waitFor();
      assert.equal(await dlg.getByText("登记开打", { exact: true }).count(), 0);
      await dlg.locator("#mat-slice summary").click();
      await dlg.getByRole("button", { name: "下载历史切片文件" }).waitFor();
      await page.screenshot({ path: dir + "/rework-" + width + ".png" });
      await jump("model");
      const modelStep = dlg.locator("#mat-model");
      await modelStep
        .getByRole("button", { name: "上传模型", exact: true })
        .waitFor();
      await upload("model", "replacement.GLB");
      await modelStep.getByText(/^手动上传 ·/).waitFor();
      await modelStep.getByText("查看 GLB", { exact: true }).waitFor();
      await modelStep.locator("summary").first().waitFor();
      assert.equal(details.refined, null);
      assert.equal(await dlg.locator("#work-refine").count(), 0);
      await page.screenshot({ path: dir + "/uploaded-" + width + ".png" });
      await perform("审核通过");
      await dlg.locator("#work-refine").waitFor({ state: "attached" });
      await perform(width === 390 ? "重新建模" : "重做多视图");
      await dlg
        .locator(".mat-summary")
        .getByText("建模中", { exact: true })
        .waitFor();
      await page.keyboard.press("Escape");
      await dlg.waitFor({ state: "hidden" });
      details = structuredClone(history);
      details.tasks = [{
        id: 92, step: "refine", state: "failed", updated: created,
        refs: ["mono", "preview"], roundLimit: 10,
        rounds: [{round: 1, decision: "geometry", count: 10, vertices: 0}],
        message: "需人工复核 · 请补充掩膜",
      }];
      details.usage.push({...details.usage.at(-1), id:"pc:b", round:2, tokens:3179});
      await page.getByRole("button", { name: "订单步骤", exact: true }).click();
      const legacy = dlg.locator("#mat-refine .work-history").first();
      await legacy.getByText("第 2 轮").waitFor();
      assert.match(await legacy.innerText(), /拟调整 10 处 · 未应用修改/);
      assert.match(await legacy.innerText(), /AI 判断不确定，未采用/);
      assert.match(await legacy.innerText(), /3,179 Token/);
      assert.doesNotMatch(await legacy.innerText(), /请补充掩膜/);
      await page.keyboard.press("Escape");
      await dlg.waitFor({ state: "hidden" });
      details = structuredClone(history);
      details.stage = "model_failed";
      details.jobs = details.jobs.slice(0, 3);
      const grid = details.jobs.at(-1);
      Object.assign(grid, {
        id: 30,
        state: "failed",
        retries: 3,
        result: null,
        retryMode: "restart",
        failure: "上游维护中，请稍后再试",
      });
      await page.getByRole("button", { name: "订单步骤", exact: true }).click();
      const retry = dlg.getByRole("button", { name: "手动重试", exact: true });
      const collapsed = dlg.getByRole("button", {
        name: /生成六宫格 #30.*第4次失败/,
      });
      await collapsed.waitFor();
      assert.equal(await collapsed.getAttribute("aria-expanded"), "false");
      assert.equal(await retry.count(), 0);
      await collapsed.click();
      await retry.waitFor();
      await dlg.getByText(/自动重试已用完/).waitFor();
      await page.screenshot({ path: dir + "/retry-" + width + ".png" });
      page.once("dialog", (prompt) => prompt.dismiss());
      await retry.click();
      assert.equal(requests, 0);
      page.once("dialog", (prompt) => prompt.accept());
      await retry.click();
      await dlg.getByText("手动重试自 #30").waitFor();
      assert.equal(requests, 1);
      await retry.waitFor({ state: "detached" });
      Object.assign(details.jobs.at(-1), {
        retryOf: null,
        retries: 2,
        retryAt: created,
        failure: "维护中",
      });
      await dlg.getByRole("button", { name: "刷新订单步骤" }).click();
      await dlg.getByText(/自动重试 2\/3/).waitFor();
      assert.equal(await retry.count(), 0);
      details.stage = "modeling";
      details.model = null;
      details.jobs.push({
        ...history.jobs.at(-1),
        id: 32,
        state: "running",
        modelReady: true,
        result: null,
      });
      for (const [state, label] of [
        ["running", "下载校验中"],
        ["queued", "等待重新下载"],
        ["failed", "文件异常"],
      ]) {
        details.jobs.at(-1).state = state;
        if (state === "failed") details.stage = "model_failed";
        await dlg.getByRole("button", { name: "刷新订单步骤" }).click();
        await dlg
          .locator(".mat-summary")
          .getByText("模型已生成 · " + label)
          .waitFor();
        if (state === "failed")
          await dlg
            .getByRole("button", { name: /生成模型 #32.*第1次失败/ })
            .click();
        await dlg
          .locator("#mat-model .mat-job")
          .getByText("模型已生成 · " + label)
          .waitFor();
      }
      await dlg
        .getByRole("button", { name: /生成模型 #32.*第1次失败/ })
        .click();
      await page.screenshot({ path: dir + "/collapsed-" + width + ".png" });
      await dlg.getByRole("link", { name: "AI 任务 #32", exact: true }).click();
      const detail = page.getByRole("dialog", { name: "AI 任务 #32" });
      await detail.getByText("下载中断").waitFor();
      await detail.locator(".mat-thumb img").first().waitFor();
      await page.screenshot({ path: dir + "/task-" + width + ".png" });
      await detail.getByRole("link", { name: /调用日志/ }).click();
      await page
        .getByRole("table", { name: "AI 调用日志" })
        .getByRole("button", { name: "详情", exact: true })
        .click();
      await page
        .getByRole("dialog")
        .getByText(/GLB · 请求 2 次/)
        .waitFor();
      await page.keyboard.press("Escape");
      await page.getByRole("table").getByRole("link", { name: "#32" }).click();
      await page
        .getByRole("dialog")
        .getByRole("link", { name: "AI 设置" })
        .click();
      await page.getByText("3D 建模 · 6 视图").waitFor();
      assert.equal(await page.getByLabel("模型精度").inputValue(), "detailed");
      await page.screenshot({ path: dir + "/settings-" + width + ".png" });
      assert.equal(await page.getByLabel("超精细模式").inputValue(), "smooth");
      assert.equal(await page.getByLabel("生成纹理").inputValue(), "false");
      await page.getByLabel("生成纹理").selectOption("true");
      await page.getByLabel("超精细模式").selectOption("micro");
      await page.getByRole("button", { name: "验证权限并保存" }).click();
      await page.getByText(/已验证权限并保存/).waitFor();
      assert.equal(saved3D.directions.length, 5);
      assert.deepEqual(saved3D.requirements, {
        ...requirements,
        texture: true,
        smoothness: "micro",
      });
      await page.getByLabel("建模模型").selectOption("tripo-p2");
      assert.equal(await page.getByText("全部六视图").count(), 0);
      await page
        .getByRole("navigation", { name: "生成环节" })
        .getByText("彩图预览")
        .click();
      await page.getByLabel("预设提示词").fill("Hello {{style}}");
      await page.getByLabel("分辨率").selectOption("2k");
      await page.getByText("预览变量替换效果").click();
      await page.getByRole("button", { name: "预览提示词" }).click();
      await page.locator("pre").getByText("Hello clay").waitFor();
      assert.equal(savedPreset, undefined);
      await page.getByRole("button", { name: "保存预设" }).click();
      await page.getByText(/已保存。仅影响/).waitFor();
      assert.equal(savedPreset.preset.prompt, "Hello {{style}}");
      assert.equal(savedPreset.preset.resolution, "2k");
      assert.equal(savedPreset.kind, "preview");
      details=structuredClone(history);
      details.stage="quality";
      details.sticker={id:15,phase:"making",batch:1,eta:"2027-01-05"};
      await top.getByText("订单履约").click();
      await page.getByRole("button",{name:"订单步骤",exact:true}).click();
      await dlg.getByText(/此码尚未入库/).waitFor();
      assert.equal(await dlg.getByLabel("实物二维码").count(), 0);
      details.sticker={id:15,phase:"ready",batch:1,location:"A03"};
      await dlg.getByRole("button",{name:"刷新订单步骤"}).click();
      await dlg.getByLabel("实际生产成本（分）").fill("1300");
      await dlg.getByLabel("实物二维码").fill("https://fixture.example/v/sample");
      await page.screenshot({path:dir+"/qr-verify-"+width+".png"});
      await dlg.getByRole("button",{name:"质检通过并核码"}).click();
      await dlg.getByLabel("物流单号").fill("track-fixture");
      assert.equal(await dlg.getByLabel("实物二维码").inputValue(),"");
      await dlg.getByLabel("实物二维码").fill("https://fixture.example/v/sample");
      await dlg.getByRole("button",{name:"核码发货"}).click();
      await dlg.getByLabel("实物二维码").waitFor({state:"detached"});
      assert.equal(details.stage,"shipped");
      await page.keyboard.press("Escape");
      await dlg.waitFor({state:"hidden"});
      assert.equal(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= window.innerWidth + 1,
        ),
        true,
      );
      assert.deepEqual(errors, []);
      console.log("Passed at width", width);
    } catch (error) {
      await page.screenshot({ path: dir + "/failure-" + width + ".png" });
      throw error;
    }
    await page.close();
  }
} finally {
  await browser.close();
  server.httpServer.close();
}
