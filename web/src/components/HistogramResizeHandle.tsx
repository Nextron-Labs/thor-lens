import { useCallback, useState } from 'react';
import { Box } from '@mantine/core';

// The handle under the timeline histogram that sets its height, by mouse or
// with the arrow keys, between 40 and 300 px.
export function HistogramResizeHandle({
  histogramHeight,
  setHistogramHeight,
}: {
  histogramHeight: number;
  setHistogramHeight: (height: number | ((height: number) => number)) => void;
}) {
  const [isResizing, setIsResizing] = useState(false);

  const handleResizeStart = (e: React.MouseEvent) => {
    e.preventDefault();
    const startY = e.clientY;
    const startHeight = histogramHeight;

    const handleMove = (moveEvent: MouseEvent) => {
      const delta = moveEvent.clientY - startY;
      setHistogramHeight(Math.max(40, Math.min(300, startHeight + delta)));
    };

    const handleUp = () => {
      setIsResizing(false);
      document.removeEventListener('mousemove', handleMove);
      document.removeEventListener('mouseup', handleUp);
    };

    setIsResizing(true);
    document.addEventListener('mousemove', handleMove);
    document.addEventListener('mouseup', handleUp);
  };

  const adjustHistogramHeight = useCallback((delta: number) => {
    setHistogramHeight((height) => Math.max(40, Math.min(300, height + delta)));
  }, [setHistogramHeight]);

  return (
    <Box
      onMouseDown={handleResizeStart}
      role="separator"
      aria-label="Resize timeline height"
      aria-orientation="horizontal"
      aria-valuemin={40}
      aria-valuemax={300}
      aria-valuenow={histogramHeight}
      tabIndex={0}
      onKeyDown={(event) => {
        if (event.key === 'ArrowUp') {
          event.preventDefault();
          adjustHistogramHeight(-10);
        }
        if (event.key === 'ArrowDown') {
          event.preventDefault();
          adjustHistogramHeight(10);
        }
      }}
      style={{
        height: 4,
        background: isResizing ? 'var(--mantine-color-forensicBlue-5)' : 'var(--mantine-color-dark-5)',
        cursor: 'ns-resize',
        borderRadius: 2,
        marginTop: 2,
        transition: 'background 0.2s',
      }}
      onMouseEnter={(e) => !isResizing && (e.currentTarget.style.background = 'var(--mantine-color-forensicBlue-5)')}
      onMouseLeave={(e) => !isResizing && (e.currentTarget.style.background = 'var(--mantine-color-dark-5)')}
    />
  );
}
