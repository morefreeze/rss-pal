# pdfextract

## Overview
Converts raw PDF bytes into per-page text, embedded raster image references, and page-sectioned article Markdown by invoking `poppler-utils` (`pdfinfo`, `pdftotext`, `pdfimages`, `pdftoppm`) and `tesseract` via `os/exec`. Provides a fast digital-PDF extraction path (`ExtractFast`) that signals likely-scanned PDFs via `ErrNoText`, a 300-DPI OCR fallback path (`ExtractWithOCR`), deferred Markdown assembly (`BuildMarkdown`), and on-disk article image storage under `<base>/article_images/<articleID>/`.

## Interface
- Types: `Result` `[pdfextract.go:Result]`, `PageContent` `[pdfextract.go:PageContent]`, `ImageRef` `[pdfextract.go:ImageRef]`.
- Constants & sentinels: `MaxImagesPerPDF` (`100`) `[pdfextract.go:MaxImagesPerPDF]`, `MinTextForDigital` (`200`) `[pdfextract.go:MinTextForDigital]`, `ErrNoText` `[pdfextract.go:ErrNoText]`.
- Extraction & rendering: `ExtractFast(ctx, pdfBytes)` `[pdfextract.go:ExtractFast]`, `ExtractWithOCR(ctx, pdfBytes)` `[pdfextract.go:ExtractWithOCR]`, `BuildMarkdown(r *Result, articleID int)` `[markdown.go:BuildMarkdown]`.
- Image storage: `ImagePath(base string, articleID, idx int, format string)` `[storage.go:ImagePath]`, `WriteImages(base string, articleID int, imgs []ImageRef)` `[storage.go:WriteImages]`, `RemoveImageDir(base string, articleID int)` `[storage.go:RemoveImageDir]`.

## Invariants
- `ExtractFast` sums UTF-8 runes across all extracted pages and returns `(partialResult, ErrNoText)` when `totalRunes < MinTextForDigital` (`200`) `[pdfextract.go:MinTextForDigital]`, `[pdfextract.go:ErrNoText]`, `[pdfextract.go:ExtractFast]`.
- Both `ExtractFast` and `ExtractWithOCR` leave `Result.Markdown` empty; callers must call `BuildMarkdown(r, articleID)` once `articleID` is known `[pdfextract.go:ExtractFast]`, `[pdfextract.go:ExtractWithOCR]`, `[markdown.go:BuildMarkdown]`.
- `assembleMarkdown` omits pages with both blank text and no images, formats non-empty pages as `## 第 <PageNum> 页` with `/api/articles/<articleID>/images/<idx>.<format>` links, and appends a Chinese truncation note whenever `TotalImagesOriginal > TotalImagesKept` `[markdown.go:assembleMarkdown]`.
- `extractImages` deduplicates by SHA-256 hex, caps retained images at `MaxImagesPerPDF` (`100`), normalizes `"jpeg"` to `"jpg"`, drops full-page scans (`width >= 1500 && height >= 1500 && width*height >= 4_000_000`), and assigns sequential 0-based `Idx` values; `distributeImages` falls back to page 1 for out-of-range page numbers `[images.go:extractImages]`, `[images.go:isLikelyPageScan]`, `[pdfextract.go:distributeImages]`.
- `chooseOCRLangs` probes `tesseract --list-langs` once per process (`sync.Once`), preferring `"chi_sim+eng"`, then `"eng"`, then `"chi_sim"`, defaulting to `"eng"` on error `[ocr.go:chooseOCRLangs]`.
- Per-page OCR failures in `extractWithOCR` do not abort extraction; errors are flattened, truncated to 200 bytes, and stored inline as `> [第 <pageNum> 页 OCR 失败：<msg>]` `[ocr.go:extractWithOCR]`.
- Title (`pdfinfo`) and text (`pdftotext`) or rasterization (`pdftoppm`) failures are fatal, whereas embedded image extraction failures are non-fatal `[pdfextract.go:ExtractFast]`, `[ocr.go:extractWithOCR]`, `[exec.go:runCmd]`.
- Image storage paths always use `<base>/article_images/<articleID>/<idx>.<format>`; `WriteImages` overwrites existing files and `RemoveImageDir` succeeds when the directory does not exist `[storage.go:ImagePath]`, `[storage.go:WriteImages]`, `[storage.go:RemoveImageDir]`.

## Side Effects
- Executes external CLI binaries via `exec.CommandContext`: `pdfinfo`, `pdftotext`, `pdfimages`, `pdftoppm`, and `tesseract` `[exec.go:runCmd]`, `[meta.go:extractTitle]`, `[text.go:extractTextPages]`, `[images.go:listImagePages]`, `[images.go:extractImages]`, `[ocr.go:chooseOCRLangs]`, `[ocr.go:extractWithOCR]`.
- Creates and cleans up temporary directories (`pdfextract-images-*`, `pdfextract-ocr-*`) with mode-`0o600` PDF files during extraction `[images.go:extractImages]`, `[ocr.go:extractWithOCR]`.
- Creates directories (`0o755`), writes image files (`0o644`), and deletes directories on disk under `<base>/article_images/<articleID>` `[storage.go:WriteImages]`, `[storage.go:RemoveImageDir]`.
- Registers JPEG/PNG decoders globally via package-level blank imports `_ "image/jpeg"` and `_ "image/png"` `[images.go:10-11]`, and caches Tesseract languages in process-global `ocrLangsOnce`/`ocrLangs` `[ocr.go:ocrLangsOnce]`, `[ocr.go:ocrLangs]`.
- Logs page-count vs. emitted-image mismatches via `log.Printf` `[images.go:extractImages]`.

## Verification
- Run: `cd backend && go test ./internal/pdfextract`
