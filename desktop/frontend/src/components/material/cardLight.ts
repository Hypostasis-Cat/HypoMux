const radius = 180;
export { radius as cardLightRadius };
const size = 2 * radius;

function gradient(ctx: CanvasRenderingContext2D, reach: number, color: string) {
  const paint = ctx.createRadialGradient(radius, radius, 0, radius, radius, reach);
  paint.addColorStop(0, color);
  const clear = `rgb(from ${color} r g b / 0)`;
  paint.addColorStop(1, globalThis.CSS?.supports?.("color", clear) ? clear : "transparent");
  return paint;
}

// The diffuse part has no sharp detail. Sample one shared CSS-pixel tile
// instead of rasterising a radial gradient on every pointer frame.
function softLight(color: string) {
  const tile = document.createElement("canvas");
  tile.width = tile.height = size;
  const ctx = tile.getContext("2d", { willReadFrequently: true });
  if (!ctx) return;
  ctx.fillStyle = gradient(ctx, 135, color);
  ctx.globalAlpha = .05;
  ctx.fillRect(0, 0, size, size);
  const pattern = ctx.createPattern(tile, "no-repeat");
  tile.width = 0;
  return pattern ?? undefined;
}

// Rasterise only the pointer-sized patch. The first hover used to create
// filtered, masked gradients covering every card in the reflection radius.
export function createCardLight(card: HTMLElement, shared: { fill?: CanvasPattern }) {
  const layer = card.querySelector<HTMLElement>(":scope > .hm-card-light");
  if (!layer) return;
  const canvas = document.createElement("canvas");
  const scale = Math.min(window.devicePixelRatio || 1, 2);
  // Keep this small, frequently repainted texture off the GPU raster path.
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  if (!ctx) return;

  const style = getComputedStyle(layer);
  const corner = parseFloat(getComputedStyle(card).borderTopLeftRadius) || 0;
  const edge = gradient(ctx, radius, style.color);
  shared.fill ??= softLight(style.getPropertyValue("--down").trim() || style.color);
  const limit = Math.ceil(size * scale);
  const fit = (axis: "width" | "height", extent: number) => {
    const pixels = Math.min(limit, Math.ceil((extent + 2) * scale));
    if (canvas[axis] !== pixels) {
      canvas[axis] = pixels;
      canvas.style[axis] = pixels / scale + "px";
    }
  };
  layer.append(canvas);

  return {
    draw(x: number, y: number, width: number, height: number, strength: number) {
      // Short adapter rows need much less than a whole patch. Pan the
      // gradient inside the smaller buffer along the clipped dimension.
      fit("width", width);
      fit("height", height);
      // Snap to device pixels. The layer extends 1px beyond the card.
      const left = Math.round((x + 1 - radius) * scale);
      const top = Math.round((y + 1 - radius) * scale);
      const dx = canvas.width < limit ? left : 0;
      const dy = canvas.height < limit ? top : 0;
      ctx.resetTransform();
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      ctx.setTransform(scale, 0, 0, scale, dx, dy);
      ctx.beginPath();
      ctx.roundRect(.5 - left / scale, .5 - top / scale, width + 1, height + 1, corner);
      // Below this strength the reflected fill contributes at most one
      // alpha step. The brighter outline still follows the pointer.
      if (shared.fill && strength >= .08) {
        ctx.fillStyle = shared.fill;
        ctx.fill();
      }
      ctx.strokeStyle = edge;
      ctx.stroke();
      canvas.style.transform = `translate(${(left - dx) / scale}px, ${(top - dy) / scale}px)`;
      layer.style.opacity = strength.toFixed(3);
    },
    fade() { layer.style.removeProperty("opacity"); },
    dispose() {
      layer.style.removeProperty("opacity");
      canvas.remove();
      canvas.width = 0;
    },
  };
}
