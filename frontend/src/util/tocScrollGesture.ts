const MIN_READING_MS = 3000
const MAX_SAMPLE_GAP_MS = 450
const MIN_SCROLLABLE_PX = 1200
const MIN_TRAVEL_PX = 480
const MIN_RANGE_RATIO = 0.30

// Samples are positions within the article, not wheel deltas: reading back and
// forth across the same paragraph cannot buy an arbitrarily large range.
export function createTOCScrollGesture() {
  let start = 0, previous = -Infinity, low = 0, high = 0
  return (now: number, position: number, scrollable: number) => {
    if (now - previous > MAX_SAMPLE_GAP_MS) {
      start = now
      low = high = position
    }
    previous = now
    low = Math.min(low, position)
    high = Math.max(high, position)
    return scrollable > MIN_SCROLLABLE_PX && now - start > MIN_READING_MS &&
      high - low > Math.max(MIN_TRAVEL_PX, scrollable * MIN_RANGE_RATIO)
  }
}
