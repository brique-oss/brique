/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

import React from "react";

// The Launcher mark (launcher/web_ui_static/favicon.svg) is bundled into the instance portal.
const bricks = [
  [18, 2, 8, 16, "#f8e8ac"],
  [27, 5, 5, 20, "#f5d0b4"],
  [34, 10, 15, 8, "#91b9e0"],
  [9, 18, 13, 9, "#91b9e0"],
  [23, 19, 10, 9, "#f8e8ac"],
  [34, 19, 8, 15, "#c7e4ce"],
  [43, 21, 16, 7, "#f5d0b4"],
  [2, 28, 13, 8, "#f8e8ac"],
  [16, 28, 16, 6, "#c7e4ce"],
  [43, 29, 8, 13, "#91b9e0"],
  [52, 29, 9, 6, "#f8e8ac"],
  [3, 37, 12, 9, "#91b9e0"],
  [16, 35, 8, 14, "#f5d0b4"],
  [25, 35, 8, 18, "#c7e4ce"],
  [34, 35, 8, 10, "#f8e8ac"],
  [43, 43, 8, 9, "#f5d0b4"],
  [16, 50, 8, 6, "#91b9e0"],
  [34, 46, 8, 15, "#91b9e0"],
  [25, 54, 8, 8, "#f5d0b4"],
] as const;

export function BriqueLogo() {
  return (
    <svg aria-hidden="true" width="44" height="44" viewBox="0 0 64 64" stroke="#67748b" strokeWidth="0.7">
      {bricks.map(([x, y, width, height, fill]) => (
        <rect key={`${x}:${y}`} x={x} y={y} width={width} height={height} fill={fill} />
      ))}
    </svg>
  );
}
