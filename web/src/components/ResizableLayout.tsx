import { useState, useRef, useCallback, ReactNode } from 'react';
import { Box } from '@mantine/core';
import { useLocalStorage } from '@mantine/hooks';

interface ResizableLayoutProps {
  leftPanel?: ReactNode;
  centerPanel: ReactNode;
  rightPanel?: ReactNode;
  defaultLeftWidth?: number;
  defaultRightWidth?: number;
  minLeftWidth?: number;
  maxLeftWidth?: number;
  minRightWidth?: number;
  maxRightWidth?: number;
  // Each makes its side panel a complementary landmark of that name.
  leftPanelLabel?: string;
  rightPanelLabel?: string;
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
  leftPanelLabel,
  rightPanelLabel,
}: ResizableLayoutProps) {
  // Read the stored widths on the first render: useLocalStorage otherwise
  // lays out the defaults first and moves the panels once its effect has run.
  const [leftWidth, setLeftWidth] = useLocalStorage({
    key: 'thor-lens:left-panel-width:v1',
    defaultValue: defaultLeftWidth,
    getInitialValueInEffect: false,
  });
  const [rightWidth, setRightWidth] = useLocalStorage({
    key: 'thor-lens:right-panel-width:v1',
    defaultValue: defaultRightWidth,
    getInitialValueInEffect: false,
  });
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
  }, [leftWidth, minLeftWidth, maxLeftWidth, setLeftWidth]);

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
  }, [rightWidth, minRightWidth, maxRightWidth, setRightWidth]);

  const adjustLeftWidth = useCallback((delta: number) => {
    setLeftWidth((width) => Math.max(minLeftWidth, Math.min(maxLeftWidth, width + delta)));
  }, [maxLeftWidth, minLeftWidth, setLeftWidth]);

  const adjustRightWidth = useCallback((delta: number) => {
    setRightWidth((width) => Math.max(minRightWidth, Math.min(maxRightWidth, width + delta)));
  }, [maxRightWidth, minRightWidth, setRightWidth]);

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
      {leftPanel !== undefined && (
        <>
          {/* Left Panel */}
          <Box
            component={leftPanelLabel ? 'aside' : 'div'}
            aria-label={leftPanelLabel}
            style={{ width: leftWidth, flexShrink: 0, display: 'flex', flexDirection: 'column' }}
          >
            {leftPanel}
          </Box>

          {/* Left Resize Handle */}
          <Box
            onMouseDown={handleLeftMouseDown}
            role="separator"
            aria-label="Resize filters panel"
            aria-orientation="vertical"
            aria-valuemin={minLeftWidth}
            aria-valuemax={maxLeftWidth}
            aria-valuenow={leftWidth}
            tabIndex={0}
            onKeyDown={(event) => {
              if (event.key === 'ArrowLeft') {
                event.preventDefault();
                adjustLeftWidth(-10);
              }
              if (event.key === 'ArrowRight') {
                event.preventDefault();
                adjustLeftWidth(10);
              }
            }}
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
        </>
      )}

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
            role="separator"
            aria-label="Resize evidence detail panel"
            aria-orientation="vertical"
            aria-valuemin={minRightWidth}
            aria-valuemax={maxRightWidth}
            aria-valuenow={rightWidth}
            tabIndex={0}
            onKeyDown={(event) => {
              if (event.key === 'ArrowLeft') {
                event.preventDefault();
                adjustRightWidth(10);
              }
              if (event.key === 'ArrowRight') {
                event.preventDefault();
                adjustRightWidth(-10);
              }
            }}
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
          <Box
            component={rightPanelLabel ? 'aside' : 'div'}
            aria-label={rightPanelLabel}
            style={{ width: rightWidth, flexShrink: 0, display: 'flex', flexDirection: 'column' }}
          >
            {rightPanel}
          </Box>
        </>
      )}
    </Box>
  );
}
