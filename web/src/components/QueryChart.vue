<script setup lang="ts">
// Queries per clock hour of the last day; the last column is the current one.
import { computed } from "vue";
import type { TrafficPoint } from "../api/types";

const props = defineProps<{ points: TrafficPoint[] }>();

const hourMs = 3_600_000;
const halfSample = 150_000; // ms, a point counts the five minutes before it
const plot = 120; // px
const slot = 100 / 24; // percent of the width

const hours = computed(() => {
  const now = new Date();
  now.setMinutes(0, 0, 0);
  const first = now.getTime() - 23 * hourMs;
  const sums = Array.from({ length: 24 }, (_, i) => ({
    start: first + i * hourMs,
    count: 0,
  }));
  for (const { time, queries } of props.points) {
    const middle = new Date(time).getTime() - halfSample;
    const hour = sums[Math.floor((middle - first) / hourMs)];
    if (hour) {
      hour.count += queries;
    }
  }
  return sums;
});
const peak = computed(() => Math.max(...hours.value.map((h) => h.count)));
const rows = computed(() =>
  hours.value.filter((h) => h.count > 0).toReversed(),
);

const summary = computed(() => {
  if (props.points.length === 0) {
    return "No history yet: bindhole notes the queries every five minutes.";
  }
  return peak.value
    ? `Last 24 hours, at most ${peak.value} in one hour`
    : "No queries in the last 24 hours";
});

const barHeight = (count: number): number =>
  Math.max(2, (count / peak.value) * plot);
const clock = (time: number): string =>
  new Date(time).toLocaleTimeString(undefined, {
    hour: "2-digit",
    minute: "2-digit",
  });
const span = (start: number): string =>
  `${clock(start)}–${clock(start + hourMs)}`;
</script>

<template>
  <section class="panel space-y-2">
    <h2>Queries per hour</h2>
    <p class="hint">{{ summary }}</p>
    <template v-if="points.length > 0">
      <!-- The table below has it for those who cannot point at a column. -->
      <svg
        width="100%"
        :height="plot"
        class="block"
        role="img"
        aria-label="Queries per hour in the last 24 hours"
      >
        <line class="stroke-line" x1="0" x2="100%" y1="0.5" y2="0.5" />
        <line
          class="stroke-line"
          x1="0"
          x2="100%"
          :y1="plot - 0.5"
          :y2="plot - 0.5"
        />
        <g v-for="(hour, i) in hours" :key="i" class="group">
          <title>{{ span(hour.start) }}: {{ hour.count }}</title>
          <rect
            class="group-hover:fill-raised"
            fill="transparent"
            :x="`${i * slot}%`"
            :width="`${slot}%`"
            :height="plot"
          />
          <!-- The svg cuts off the bottom, so a bar is only round on top. -->
          <rect
            v-if="hour.count > 0"
            class="fill-accent"
            rx="4"
            :x="`${(i + 0.15) * slot}%`"
            :width="`${0.7 * slot}%`"
            :y="plot - barHeight(hour.count)"
            :height="barHeight(hour.count) + 4"
          />
        </g>
      </svg>
      <p class="hint flex justify-between">
        <span>24 hours ago</span>
        <span>now</span>
      </p>
    </template>
    <details v-if="rows.length > 0" class="text-sm">
      <summary class="cursor-pointer">Numbers</summary>
      <table class="table">
        <thead>
          <tr>
            <th>Hour</th>
            <th>Queries</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="row in rows" :key="row.start">
            <td>{{ span(row.start) }}</td>
            <td>{{ row.count }}</td>
          </tr>
        </tbody>
      </table>
    </details>
  </section>
</template>
