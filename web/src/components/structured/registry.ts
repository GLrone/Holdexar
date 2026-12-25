/**
 * Holdexar Structured UI System — 组件统一注册中心。
 *
 * 集中管理系统全部结构化展示组件的元数据、Schema 契约、渲染器绑定。
 */
import type { Component } from 'vue'
import type { ComponentMeta, StructuredBlock } from './types'

// 通用核心组件
import MetricGrid from './components/MetricGrid.vue'
import DataTable from './components/DataTable.vue'
import TimeSeries from './components/TimeSeries.vue'
import CoverageMatrix from './components/CoverageMatrix.vue'
import StatusBoard from './components/StatusBoard.vue'

// 通用组件 import（HL*）

export interface ComponentRegistration {
  meta: ComponentMeta
  component: Component
}

class StructuredComponentRegistry {
  private registrations = new Map<string, ComponentRegistration>()

  constructor() {
    this.initBuiltinComponents()
  }

  private initBuiltinComponents(): void {
    // ────────────── 通用核心组件 ──────────────
    this.register(
      {
        componentId: 'metric-grid',
        nameKey: 'structured.components.metricGrid',
        descriptionKey: 'structured.components.metricGrid',
        supportedDensities: ['compact', 'standard', 'expanded'],
        supportedHosts: ['view-page', 'dashboard'],
        schemaType: 'MetricGridData',
      },
      MetricGrid,
    )

    this.register(
      {
        componentId: 'data-table',
        nameKey: 'structured.components.dataTable',
        descriptionKey: 'structured.components.dataTable',
        supportedDensities: ['compact', 'standard', 'expanded'],
        supportedHosts: ['view-page', 'dashboard'],
        schemaType: 'DataTableData',
      },
      DataTable,
    )

    this.register(
      {
        componentId: 'time-series',
        nameKey: 'structured.components.timeSeries',
        descriptionKey: 'structured.components.timeSeries',
        supportedDensities: ['compact', 'standard', 'expanded'],
        supportedHosts: ['view-page', 'dashboard'],
        schemaType: 'TimeSeriesData',
      },
      TimeSeries,
    )

    this.register(
      {
        componentId: 'coverage-matrix',
        nameKey: 'structured.components.coverageMatrix',
        descriptionKey: 'structured.components.coverageMatrix',
        supportedDensities: ['compact', 'standard', 'expanded'],
        supportedHosts: ['view-page', 'dashboard'],
        schemaType: 'CoverageMatrixData',
      },
      CoverageMatrix,
    )

    this.register(
      {
        componentId: 'status-board',
        nameKey: 'structured.components.statusBoard',
        descriptionKey: 'structured.components.statusBoard',
        supportedDensities: ['compact', 'standard', 'expanded'],
        supportedHosts: ['view-page', 'dashboard'],
        schemaType: 'StatusBoardData',
      },
      StatusBoard,
    )
  }

  /** 注册展示组件 */
  register(meta: ComponentMeta, component: Component): void {
    if (this.registrations.has(meta.componentId)) {
      console.warn(`[HSUI] Component ${meta.componentId} is already registered. Overwriting.`)
    }
    this.registrations.set(meta.componentId, { meta, component })
  }

  /** 获取组件渲染器 */
  getComponent(componentId: string): Component | undefined {
    return this.registrations.get(componentId)?.component
  }
}

export const registry = new StructuredComponentRegistry()

/**
 * 校验并确保 StructuredBlock 实例格式有效
 */
export function validateBlock(block: unknown): block is StructuredBlock {
  if (!block || typeof block !== 'object') return false
  const b = block as Record<string, unknown>
  if (typeof b.id !== 'string' || !b.id) return false
  if (typeof b.componentId !== 'string' || !b.componentId) return false
  if (!b.status) return false
  return true
}
