// 阿里雲 Region 代碼對應繁體中文地名；未收錄者回退原始代碼。
const ALIYUN_REGION_NAMES: Record<string, string> = {
  'cn-hongkong': '香港',
  'cn-hangzhou': '杭州',
  'cn-shanghai': '上海',
  'cn-beijing': '北京',
  'cn-shenzhen': '深圳',
  'cn-guangzhou': '廣州',
  'cn-chengdu': '成都',
  'cn-zhangjiakou': '張家口',
  'cn-heyuan': '河源',
  'cn-wulanchabu': '烏蘭察布',
  'ap-northeast-1': '東京',
  'ap-northeast-2': '首爾',
  'ap-southeast-1': '新加坡',
  'ap-southeast-2': '雪梨',
  'ap-southeast-3': '吉隆坡',
  'ap-southeast-5': '雅加達',
  'ap-south-1': '孟買',
  'us-west-1': '美國西部',
  'us-east-1': '美國東部',
  'eu-central-1': '法蘭克福',
  'eu-west-1': '倫敦',
  'me-east-1': '杜拜',
}

export const ALIYUN_REGION_OPTIONS = Object.entries(ALIYUN_REGION_NAMES).map(([value, name]) => ({ value, name }))

export function aliyunRegionLabel(region: string): string {
  const name = ALIYUN_REGION_NAMES[region]
  return name ? `${region} ${name}` : region
}

/** 中國內地流量池（cn-* 但不含香港），與後端 aliyun.IsMainlandRegion 一致。 */
export function aliyunIsMainland(region: string): boolean {
  return region.startsWith('cn-') && region !== 'cn-hongkong'
}
