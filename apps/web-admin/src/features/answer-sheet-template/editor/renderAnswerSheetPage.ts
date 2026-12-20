import type { PDFDocumentProxy } from "pdfjs-dist";

type PDFPage = Awaited<ReturnType<PDFDocumentProxy["getPage"]>>;

/** 按原页比例生成有界图像；识别坐标保持0～1，独立于编辑器当前翻到哪一页。 */
export async function renderAnswerSheetPage(page: PDFPage | undefined, imageURL?: string) {
  const canvas = document.createElement("canvas");
  const context = canvas.getContext("2d", { willReadFrequently: true });
  if (!context) throw new Error("浏览器无法读取答题卡图像");
  if (page) {
    const base = page.getViewport({ scale: 1 });
    const viewport = page.getViewport({ scale: Math.min(2.5, 1800 / Math.max(base.width, base.height)) });
    canvas.width = Math.ceil(viewport.width); canvas.height = Math.ceil(viewport.height);
    await page.render({ canvas, canvasContext: context, viewport }).promise;
  } else {
    if (!imageURL) throw new Error("答题卡图片尚未加载完成");
    const image = await new Promise<HTMLImageElement>((resolve, reject) => {
      const node = new Image();
      node.onload = () => resolve(node);
      node.onerror = () => reject(new Error("答题卡图片无法读取，请重新上传"));
      node.src = imageURL;
    });
    const scale = Math.min(1, 1800 / Math.max(image.naturalWidth, image.naturalHeight));
    canvas.width = Math.max(1, Math.round(image.naturalWidth * scale));
    canvas.height = Math.max(1, Math.round(image.naturalHeight * scale));
    context.fillStyle = "white"; context.fillRect(0, 0, canvas.width, canvas.height);
    context.drawImage(image, 0, 0, canvas.width, canvas.height);
  }
  return canvas;
}
