import { useEffect, useRef, useState } from "react";
import * as T from "three";
import type { PrintReport } from "./material-flow";
import { OrbitControls } from "three/addons/controls/OrbitControls.js";
import { GLTFLoader } from "three/addons/loaders/GLTFLoader.js";
import { STLLoader } from "three/addons/loaders/STLLoader.js";

function dispose(root: T.Object3D) {
  root.traverse((node) => {
    if (!(node instanceof T.Mesh || node instanceof T.Points)) return;
    node.geometry.dispose();
    for (const m of [node.material].flat()) {
      for (const v of Object.values(m))
        if (v instanceof T.Texture) {
          v.dispose();
          v.source.data?.close?.();
        }
      m.dispose();
    }
  });
}

async function parse(data: ArrayBuffer, glb: boolean) {
  if (glb) {
    const manager = new T.LoadingManager();
    manager.setURLModifier((url) => {
      if (!url.startsWith("blob:") && !url.startsWith("data:"))
        throw Error("External asset");
      return url;
    });
    return (await new GLTFLoader(manager).parseAsync(data, "")).scene;
  }
  const model = new T.Mesh(
    new STLLoader().parse(data),
    new T.MeshStandardMaterial({ color: 0xf6f2e9 }),
  );
  model.rotation.x = -Math.PI / 2;
  return model;
}

export default function ModelPreview({
  file,
  glb,
  report,
}: {
  file: Blob;
  glb: boolean;
  report?: PrintReport;
}) {
  const overlay = useRef<{
    toggle: () => void;
    focus: () => void;
    slope: () => void;
  } | null>(null);
  const [visible, show] = useState(true);
  const [slope, showSlope] = useState(false);
  const ref = useRef<HTMLCanvasElement>(null);
  const [state, set] = useState("正在解析模型…");
  useEffect(() => {
    const canvas = ref.current!;
    let closed = false,
      renderer: T.WebGLRenderer | undefined,
      controls: OrbitControls | undefined,
      observer: ResizeObserver | undefined;
    const scene = new T.Scene();
    file
      .arrayBuffer()
      .then((data) => parse(data, glb))
      .then((model) => {
        if (closed) {
          dispose(model);
          return;
        }
        scene.add(model);
        const box = new T.Box3().setFromObject(model);
        const r = box.getBoundingSphere(new T.Sphere()).radius;
        if (!Number.isFinite(r) || r <= 0) throw Error();
        const center = box.getCenter(new T.Vector3());
        model.position.sub(center);
        renderer = new T.WebGLRenderer({
          canvas,
          antialias: true,
          alpha: true,
        });
        renderer.setPixelRatio(Math.min(devicePixelRatio, 2));
        const camera = new T.PerspectiveCamera(38, 1, r / 100, r * 100);
        const light = new T.DirectionalLight(0xffffff, 2.25);
        light.position.set(3, 6, 4);
        scene.add(light, new T.HemisphereLight(0xffffff, 0xe4e4eb, 1.9));
        camera.position.set(0, r * 0.45, r * 3.25);
        controls = new OrbitControls(camera, canvas);
        controls.enablePan = false;
        controls.minDistance = r * 0.6;
        controls.maxDistance = r * 12;
        const render = () => renderer?.render(scene, camera);
        if (report) {
          const marked = report.markers.map(([x, y, z]) =>
            new T.Vector3(x, z, -y).multiplyScalar(glb ? 0.001 : 1).sub(center),
          );
          const spots = new T.Points(
            new T.BufferGeometry().setFromPoints(marked),
            new T.PointsMaterial({
              color: 0xffac27,
              size: 6,
              sizeAttenuation: false,
              depthTest: false,
              depthWrite: false,
              transparent: true,
              opacity: 0.9,
            }),
          );
          spots.renderOrder = 4;
          scene.add(spots);
          show(true);
          showSlope(false);
          let angles: T.Mesh | undefined;
          const orbit = controls;
          overlay.current = {
            toggle() {
              spots.visible = !spots.visible;
              show(spots.visible);
              render();
            },
            focus() {
              if (!marked.length) return;
              spots.visible = true;
              show(true);
              orbit.enablePan = true;
              orbit.minDistance = 0.06 * r;
              orbit.target.copy(marked[0]);
              camera.position
                .copy(marked[0])
                .add(new T.Vector3(0, 0.08 * r, 0.45 * r));
              orbit.update();
              render();
            },
            slope() {
              if (!(model instanceof T.Mesh)) return;
              if (!angles) {
                const geo = model.geometry as T.BufferGeometry;
                const pos = geo.getAttribute("position");
                const normal = geo.getAttribute("normal");
                geo.computeBoundingBox();
                const low = geo.boundingBox!.min.z;
                const indexes = [];
                for (let i = 0; i < pos.count; i += 3) {
                  if (
                    normal.getZ(i) < -Math.SQRT1_2 &&
                    Math.max(pos.getZ(i), pos.getZ(i + 1), pos.getZ(i + 2)) >
                      low + 0.05
                  )
                    indexes.push(i, i + 1, i + 2);
                }
                const patches = new T.BufferGeometry();
                patches.setAttribute("position", pos);
                patches.setIndex(indexes);
                angles = new T.Mesh(
                  patches,
                  new T.MeshBasicMaterial({
                    color: 0x56c3ff,
                    polygonOffset: true,
                    polygonOffsetFactor: -1,
                    polygonOffsetUnits: -1,
                  }),
                );
                model.add(angles);
              } else angles.visible = !angles.visible;
              showSlope(angles.visible);
              render();
            },
          };
        }
        controls.addEventListener("change", render);
        observer = new ResizeObserver(() => {
          const w = canvas.clientWidth,
            h = canvas.clientHeight;
          if (!w || !h) return;
          camera.aspect = w / h;
          camera.fov = T.MathUtils.radToDeg(
            2 * Math.atan(Math.tan((Math.PI * 19) / 180) / Math.min(1, w / h)),
          );
          camera.updateProjectionMatrix();
          renderer?.setSize(w, h, false);
          render();
        });
        observer.observe(canvas);
        set("");
      })
      .catch(() => {
        if (!closed) set("浏览器无法预览此模型，请下载查看");
      });
    return () => {
      closed = true;
      overlay.current = null;
      observer?.disconnect();
      controls?.dispose();
      dispose(scene);
      renderer?.dispose();
    };
  }, [file, glb, report]);
  return (
    <>
      <canvas ref={ref} hidden={!!state} aria-label="拖动旋转，滚轮缩放" />
      {!state && report && (
        <div className="inspection-view">
          {report.markers.length > 0 && (
            <>
              <button
                aria-pressed={visible}
                onClick={() => overlay.current?.toggle()}
              >
                薄壁标记 · {report.markers.length}
              </button>
              <button onClick={() => overlay.current?.focus()}>
                定位最薄点
              </button>
              <span>橙点可穿透显示，最多 256 处</span>
            </>
          )}
          {!glb && (
            <button
              aria-pressed={slope}
              onClick={() => overlay.current?.slope()}
            >
              悬垂面 · 蓝色
            </button>
          )}
        </div>
      )}
      <small>{state || "拖动旋转 · 滚轮缩放"}</small>
    </>
  );
}
