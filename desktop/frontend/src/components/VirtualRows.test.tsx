// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useRef } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { VirtualRows } from "./VirtualRows";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("only observes rows entering the window and detaches rows that leave", async () => {
  const observed = vi.fn();
  const detached = vi.fn();
  vi.stubGlobal("ResizeObserver", class {
    observe = observed;
    unobserve = detached;
    disconnect() {}
  });
  const view = render(<List count={1000} />);
  const scroller = screen.getByTestId("scroll");
  const first = screen.getByText("Row 0").parentElement;
  observed.mockClear();
  scroller.scrollTop = 72;
  fireEvent.scroll(scroller);
  const next = await screen.findByText("Row 13");
  expect(observed.mock.calls).toEqual([[next.parentElement]]);
  expect(detached).not.toHaveBeenCalled();
  scroller.scrollTop = 720;
  fireEvent.scroll(scroller);
  await waitFor(() => expect(detached).toHaveBeenCalledWith(first));
  const last = screen.getByText("Row 22").parentElement;
  view.unmount();
  expect(detached).toHaveBeenCalledWith(last);
});

it("only builds newly visible rows on scroll and refreshes reused keys when data changes", async () => {
  const scrollRef = { current: null as HTMLDivElement | null };
  const draw = vi.fn((i: number) => <article>Row {i}</article>);
  const rows = Array.from({length: 1000}, (_, i) => ({
    key: String(i), estimate: 72, render: () => draw(i),
  }));
  const view = (items: typeof rows) => <div ref={scrollRef}><VirtualRows rows={items} scrollRef={scrollRef} /></div>;
  const { rerender } = render(view(rows));
  expect(screen.getByText("Row 12")).toBeTruthy();
  draw.mockClear();
  scrollRef.current!.scrollTop = 72;
  fireEvent.scroll(scrollRef.current!);
  await screen.findByText("Row 13");
  expect(draw.mock.calls).toEqual([[13]]);
  rerender(view(rows.map((row, i) => i === 12 ? { ...row, render: () => <article>Updated</article> } : row)));
  expect(screen.getByText("Updated")).toBeTruthy();
  expect(screen.queryByText("Row 12")).toBeNull();
});

function List({ count }: { count: number }) {
  const scrollRef = useRef<HTMLDivElement>(null);
  return <div data-testid="scroll" ref={scrollRef}>
    <VirtualRows scrollRef={scrollRef} rows={Array.from({ length: count }, (_, index) => ({
      key: String(index), estimate: 72, render: () => <article>Row {index}</article>,
    }))} />
  </div>;
}
it("renders a bounded window for 1000 rows and reaches the last row on scroll", async () => {
  const view = render(<List count={1000} />);
  expect(screen.getAllByRole("article").length).toBeLessThan(30);
  expect(screen.queryByText("Row 999")).toBeNull();
  const scroller = screen.getByTestId("scroll");
  scroller.scrollTop = 71400;
  fireEvent.scroll(scroller);
  await waitFor(() => expect(screen.getByText("Row 999")).toBeTruthy());
  expect(screen.queryByText("Row 0")).toBeNull();
  expect(screen.getAllByRole("article").length).toBeLessThan(30);
  // Filtering while at the bottom must not leave an empty window.
  view.rerender(<List count={100} />);
  expect(screen.getByText("Row 99")).toBeTruthy();
  view.rerender(<List count={3} />);
  expect(screen.getAllByRole("article")).toHaveLength(3);
});
