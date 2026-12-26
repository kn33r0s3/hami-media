import { spawn } from 'node:child_process';
import http from 'node:http';
import fs from 'node:fs';
import { findChrome } from './chrome-path.mjs';

const chromePath = findChrome();

// Test runner script that opens tabs in Chrome for Streamer and Viewer,
// and tests S4, S5, S6, S7, S8, S9, S10, S11 in a single orchestrated flow.
