import { useEffect, useRef, useState } from "react";
import * as T from "three";
import { OrbitControls } from "three/addons/controls/OrbitControls.js";
import { GLTFLoader } from "three/addons/loaders/GLTFLoader.js";
import { STLLoader } from "three/addons/loaders/STLLoader.js";

function dispose(root: T.Object3D) {
  root.traverse((node) => {
    if (!(node instanceof T.Mesh)) return;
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
}: {
  file: Blob;
  glb: boolean;
}) {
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
        model.position.sub(box.getCenter(new T.Vector3()));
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
      observer?.disconnect();
      controls?.dispose();
      dispose(scene);
      renderer?.dispose();
    };
  }, [file, glb]);
  return (
    <>
      <canvas ref={ref} hidden={!!state} aria-label="拖动旋转，滚轮缩放" />
      <small>{state || "拖动旋转 · 滚轮缩放"}</small>
    </>
  );
}
