import { useState, useRef, useCallback, ReactNode } from 'react';
import { Box } from '@mantine/core';

interface ResizableLayoutProps {
  leftPanel: ReactNode;
  centerPanel: ReactNode;
  rightPanel?: ReactNode;
  defaultLeftWidth?: number;
  defaultRightWidth?: number;
  minLeftWidth?: number;
  maxLeftWidth?: number;
  minRightWidth?: number;
  maxRightWidth?: number;
}

export function ResizableLayout({
  leftPanel,
  centerPanel,
  rightPanel,
  defaultLeftWidth = 220,
  defaultRightWidth = 350,
  minLeftWidth = 150,
  maxLeftWidth = 400,
  minRightWidth = 280,
  maxRightWidth = 600,
}: ResizableLayoutProps) {
  const [leftWidth, setLeftWidth] = useState(defaultLeftWidth);
  const [rightWidth, setRightWidth] = useState(defaultRightWidth);
  const [isResizingLeft, setIsResizingLeft] = useState(false);
  const [isResizingRight, setIsResizingRight] = useState(false);
  const containerRef = useRef<HTMLDivElement>(null);

  const handleLeftMouseDown = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    setIsResizingLeft(true);

    const startX = e.clientX;
    const startWidth = leftWidth;

    const handleMouseMove = (moveEvent: MouseEvent) => {
      const delta = moveEvent.clientX - startX;
      const newWidth = Math.max(minLeftWidth, Math.min(maxLeftWidth, startWidth + delta));
      setLeftWidth(newWidth);
    };

    const handleMouseUp = () => {
      setIsResizingLeft(false);
      document.removeEventListener('mousemove', handleMouseMove);
      document.removeEventListener('mouseup', handleMouseUp);
    };

    document.addEventListener('mousemove', handleMouseMove);
    document.addEventListener('mouseup', handleMouseUp);
  }, [leftWidth, minLeftWidth, maxLeftWidth]);

  const handleRightMouseDown = useCallback((e: React.MouseEvent) => {
    e.preventDefault();
    setIsResizingRight(true);

    const startX = e.clientX;
    const startWidth = rightWidth;

    const handleMouseMove = (moveEvent: MouseEvent) => {
      const delta = startX - moveEvent.clientX;
      const newWidth = Math.max(minRightWidth, Math.min(maxRightWidth, startWidth + delta));
      setRightWidth(newWidth);
    };

    const handleMouseUp = () => {
      setIsResizingRight(false);
      document.removeEventListener('mousemove', handleMouseMove);
      document.removeEventListener('mouseup', handleMouseUp);
    };

    document.addEventListener('mousemove', handleMouseMove);
    document.addEventListener('mouseup', handleMouseUp);
  }, [rightWidth, minRightWidth, maxRightWidth]);

  return (
    <Box
      ref={containerRef}
      style={{
        display: 'flex',
        flex: 1,
        minHeight: 0,
        overflow: 'hidden',
      }}
    >
      {/* Left Panel */}
      <Box style={{ width: leftWidth, flexShrink: 0, display: 'flex', flexDirection: 'column' }}>
        {leftPanel}
      </Box>

      {/* Left Resize Handle */}
      <Box
        onMouseDown={handleLeftMouseDown}
        style={{
          width: 4,
          cursor: 'col-resize',
          background: isResizingLeft ? 'var(--mantine-color-forensicBlue-5)' : 'var(--mantine-color-dark-5)',
          transition: isResizingLeft ? 'none' : 'background 0.2s',
          flexShrink: 0,
        }}
        onMouseEnter={(e) => !isResizingLeft && (e.currentTarget.style.background = 'var(--mantine-color-forensicBlue-5)')}
        onMouseLeave={(e) => !isResizingLeft && (e.currentTarget.style.background = 'var(--mantine-color-dark-5)')}
      />

      {/* Center Panel */}
      <Box style={{ flex: 1, minWidth: 0, display: 'flex', flexDirection: 'column' }}>
        {centerPanel}
      </Box>

      {/* Right Panel (optional) */}
      {rightPanel && (
        <>
          {/* Right Resize Handle */}
          <Box
            onMouseDown={handleRightMouseDown}
            style={{
              width: 4,
              cursor: 'col-resize',
              background: isResizingRight ? 'var(--mantine-color-forensicBlue-5)' : 'var(--mantine-color-dark-5)',
              transition: isResizingRight ? 'none' : 'background 0.2s',
              flexShrink: 0,
            }}
            onMouseEnter={(e) => !isResizingRight && (e.currentTarget.style.background = 'var(--mantine-color-forensicBlue-5)')}
            onMouseLeave={(e) => !isResizingRight && (e.currentTarget.style.background = 'var(--mantine-color-dark-5)')}
          />

          {/* Right Panel */}
          <Box style={{ width: rightWidth, flexShrink: 0, display: 'flex', flexDirection: 'column' }}>
            {rightPanel}
          </Box>
        </>
      )}
    </Box>
  );
}

