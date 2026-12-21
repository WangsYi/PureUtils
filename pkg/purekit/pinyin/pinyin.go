package pinyin

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

const (
	cjkStart = 0x4E00
	cjkEnd   = 0x9FFF
)

var (
	// cjkTable stores 1-based indices into syllables for U+4E00..U+9FFF.
	// Stored as a fixed pointer-free array so runtime lookups are O(1) without GC overhead.
	cjkTable [cjkEnd - cjkStart + 1]uint16

	// syllables[1..] lists every distinct lowercase syllable string.
	syllables = []string{""}
	sylIndex  = map[string]uint16{}
)

type gbBoundary struct {
	startRune rune
	py        string
	gbkCode   uint16
}

// Verified GB2312 Level-1 syllable boundaries (0xB0A1..0xD7F9, strictly ordered by GBK code).
var gbLevel1Boundaries = []gbBoundary{
	{startRune: '啊', py: "a"},
	{startRune: '埃', py: "ai"},
	{startRune: '鞍', py: "an"},
	{startRune: '肮', py: "ang"},
	{startRune: '凹', py: "ao"},
	{startRune: '芭', py: "ba"},
	{startRune: '白', py: "bai"},
	{startRune: '斑', py: "ban"},
	{startRune: '邦', py: "bang"},
	{startRune: '苞', py: "bao"},
	{startRune: '杯', py: "bei"},
	{startRune: '奔', py: "ben"},
	{startRune: '崩', py: "beng"},
	{startRune: '逼', py: "bi"},
	{startRune: '鞭', py: "bian"},
	{startRune: '标', py: "biao"},
	{startRune: '憋', py: "bie"},
	{startRune: '彬', py: "bin"},
	{startRune: '兵', py: "bing"},
	{startRune: '玻', py: "bo"},
	{startRune: '捕', py: "bu"},
	{startRune: '擦', py: "ca"},
	{startRune: '猜', py: "cai"},
	{startRune: '餐', py: "can"},
	{startRune: '苍', py: "cang"},
	{startRune: '操', py: "cao"},
	{startRune: '厕', py: "ce"},
	{startRune: '层', py: "ceng"},
	{startRune: '插', py: "cha"},
	{startRune: '拆', py: "chai"},
	{startRune: '搀', py: "chan"},
	{startRune: '昌', py: "chang"},
	{startRune: '超', py: "chao"},
	{startRune: '车', py: "che"},
	{startRune: '郴', py: "chen"},
	{startRune: '撑', py: "cheng"},
	{startRune: '吃', py: "chi"},
	{startRune: '充', py: "chong"},
	{startRune: '抽', py: "chou"},
	{startRune: '初', py: "chu"},
	{startRune: '揣', py: "chuai"},
	{startRune: '川', py: "chuan"},
	{startRune: '疮', py: "chuang"},
	{startRune: '吹', py: "chui"},
	{startRune: '春', py: "chun"},
	{startRune: '戳', py: "chuo"},
	{startRune: '疵', py: "ci"},
	{startRune: '聪', py: "cong"},
	{startRune: '凑', py: "cou"},
	{startRune: '粗', py: "cu"},
	{startRune: '蹿', py: "cuan"},
	{startRune: '摧', py: "cui"},
	{startRune: '村', py: "cun"},
	{startRune: '磋', py: "cuo"},
	{startRune: '搭', py: "da"},
	{startRune: '呆', py: "dai"},
	{startRune: '耽', py: "dan"},
	{startRune: '当', py: "dang"},
	{startRune: '刀', py: "dao"},
	{startRune: '德', py: "de"},
	{startRune: '蹬', py: "deng"},
	{startRune: '堤', py: "di"},
	{startRune: '颠', py: "dian"},
	{startRune: '碉', py: "diao"},
	{startRune: '跌', py: "die"},
	{startRune: '丁', py: "ding"},
	{startRune: '丢', py: "diu"},
	{startRune: '东', py: "dong"},
	{startRune: '兜', py: "dou"},
	{startRune: '都', py: "du"},
	{startRune: '端', py: "duan"},
	{startRune: '堆', py: "dui"},
	{startRune: '墩', py: "dun"},
	{startRune: '掇', py: "duo"},
	{startRune: '蛾', py: "e"},
	{startRune: '恩', py: "en"},
	{startRune: '而', py: "er"},
	{startRune: '发', py: "fa"},
	{startRune: '藩', py: "fan"},
	{startRune: '坊', py: "fang"},
	{startRune: '菲', py: "fei"},
	{startRune: '芬', py: "fen"},
	{startRune: '丰', py: "feng"},
	{startRune: '佛', py: "fo"},
	{startRune: '否', py: "fou"},
	{startRune: '夫', py: "fu"},
	{startRune: '噶', py: "ga"},
	{startRune: '该', py: "gai"},
	{startRune: '干', py: "gan"},
	{startRune: '冈', py: "gang"},
	{startRune: '篙', py: "gao"},
	{startRune: '哥', py: "ge"},
	{startRune: '给', py: "gei"},
	{startRune: '根', py: "gen"},
	{startRune: '耕', py: "geng"},
	{startRune: '工', py: "gong"},
	{startRune: '钩', py: "gou"},
	{startRune: '辜', py: "gu"},
	{startRune: '刮', py: "gua"},
	{startRune: '乖', py: "guai"},
	{startRune: '棺', py: "guan"},
	{startRune: '光', py: "guang"},
	{startRune: '瑰', py: "gui"},
	{startRune: '辊', py: "gun"},
	{startRune: '锅', py: "guo"},
	{startRune: '哈', py: "ha"},
	{startRune: '骸', py: "hai"},
	{startRune: '酣', py: "han"},
	{startRune: '夯', py: "hang"},
	{startRune: '壕', py: "hao"},
	{startRune: '呵', py: "he"},
	{startRune: '嘿', py: "hei"},
	{startRune: '痕', py: "hen"},
	{startRune: '哼', py: "heng"},
	{startRune: '轰', py: "hong"},
	{startRune: '喉', py: "hou"},
	{startRune: '呼', py: "hu"},
	{startRune: '花', py: "hua"},
	{startRune: '槐', py: "huai"},
	{startRune: '欢', py: "huan"},
	{startRune: '荒', py: "huang"},
	{startRune: '灰', py: "hui"},
	{startRune: '昏', py: "hun"},
	{startRune: '豁', py: "huo"},
	{startRune: '击', py: "ji"},
	{startRune: '嘉', py: "jia"},
	{startRune: '歼', py: "jian"},
	{startRune: '僵', py: "jiang"},
	{startRune: '蕉', py: "jiao"},
	{startRune: '揭', py: "jie"},
	{startRune: '巾', py: "jin"},
	{startRune: '荆', py: "jing"},
	{startRune: '炯', py: "jiong"},
	{startRune: '揪', py: "jiu"},
	{startRune: '鞠', py: "ju"},
	{startRune: '捐', py: "juan"},
	{startRune: '撅', py: "jue"},
	{startRune: '均', py: "jun"},
	{startRune: '喀', py: "ka"},
	{startRune: '开', py: "kai"},
	{startRune: '刊', py: "kan"},
	{startRune: '康', py: "kang"},
	{startRune: '考', py: "kao"},
	{startRune: '苛', py: "ke"},
	{startRune: '肯', py: "ken"},
	{startRune: '坑', py: "keng"},
	{startRune: '空', py: "kong"},
	{startRune: '抠', py: "kou"},
	{startRune: '枯', py: "ku"},
	{startRune: '夸', py: "kua"},
	{startRune: '块', py: "kuai"},
	{startRune: '宽', py: "kuan"},
	{startRune: '匡', py: "kuang"},
	{startRune: '亏', py: "kui"},
	{startRune: '坤', py: "kun"},
	{startRune: '括', py: "kuo"},
	{startRune: '垃', py: "la"},
	{startRune: '莱', py: "lai"},
	{startRune: '蓝', py: "lan"},
	{startRune: '琅', py: "lang"},
	{startRune: '捞', py: "lao"},
	{startRune: '勒', py: "le"},
	{startRune: '雷', py: "lei"},
	{startRune: '棱', py: "leng"},
	{startRune: '厘', py: "li"},
	{startRune: '俩', py: "lia"},
	{startRune: '联', py: "lian"},
	{startRune: '粮', py: "liang"},
	{startRune: '撩', py: "liao"},
	{startRune: '列', py: "lie"},
	{startRune: '琳', py: "lin"},
	{startRune: '玲', py: "ling"},
	{startRune: '溜', py: "liu"},
	{startRune: '龙', py: "long"},
	{startRune: '楼', py: "lou"},
	{startRune: '芦', py: "lu"},
	{startRune: '驴', py: "lv"},
	{startRune: '峦', py: "luan"},
	{startRune: '掠', py: "lue"},
	{startRune: '抡', py: "lun"},
	{startRune: '萝', py: "luo"},
	{startRune: '妈', py: "ma"},
	{startRune: '埋', py: "mai"},
	{startRune: '瞒', py: "man"},
	{startRune: '芒', py: "mang"},
	{startRune: '猫', py: "mao"},
	{startRune: '么', py: "me"},
	{startRune: '玫', py: "mei"},
	{startRune: '门', py: "men"},
	{startRune: '萌', py: "meng"},
	{startRune: '眯', py: "mi"},
	{startRune: '棉', py: "mian"},
	{startRune: '苗', py: "miao"},
	{startRune: '蔑', py: "mie"},
	{startRune: '民', py: "min"},
	{startRune: '明', py: "ming"},
	{startRune: '谬', py: "miu"},
	{startRune: '摸', py: "mo"},
	{startRune: '谋', py: "mou"},
	{startRune: '拇', py: "mu"},
	{startRune: '拿', py: "na"},
	{startRune: '氖', py: "nai"},
	{startRune: '南', py: "nan"},
	{startRune: '囊', py: "nang"},
	{startRune: '挠', py: "nao"},
	{startRune: '呢', py: "ne"},
	{startRune: '馁', py: "nei"},
	{startRune: '嫩', py: "nen"},
	{startRune: '能', py: "neng"},
	{startRune: '妮', py: "ni"},
	{startRune: '蔫', py: "nian"},
	{startRune: '娘', py: "niang"},
	{startRune: '鸟', py: "niao"},
	{startRune: '捏', py: "nie"},
	{startRune: '您', py: "nin"},
	{startRune: '柠', py: "ning"},
	{startRune: '牛', py: "niu"},
	{startRune: '脓', py: "nong"},
	{startRune: '奴', py: "nu"},
	{startRune: '女', py: "nv"},
	{startRune: '暖', py: "nuan"},
	{startRune: '虐', py: "nue"},
	{startRune: '挪', py: "nuo"},
	{startRune: '哦', py: "o"},
	{startRune: '欧', py: "ou"},
	{startRune: '啪', py: "pa"},
	{startRune: '拍', py: "pai"},
	{startRune: '攀', py: "pan"},
	{startRune: '庞', py: "pang"},
	{startRune: '抛', py: "pao"},
	{startRune: '呸', py: "pei"},
	{startRune: '喷', py: "pen"},
	{startRune: '砰', py: "peng"},
	{startRune: '坯', py: "pi"},
	{startRune: '篇', py: "pian"},
	{startRune: '飘', py: "piao"},
	{startRune: '撇', py: "pie"},
	{startRune: '拼', py: "pin"},
	{startRune: '乒', py: "ping"},
	{startRune: '坡', py: "po"},
	{startRune: '剖', py: "pou"},
	{startRune: '扑', py: "pu"},
	{startRune: '期', py: "qi"},
	{startRune: '掐', py: "qia"},
	{startRune: '牵', py: "qian"},
	{startRune: '枪', py: "qiang"},
	{startRune: '橇', py: "qiao"},
	{startRune: '切', py: "qie"},
	{startRune: '钦', py: "qin"},
	{startRune: '青', py: "qing"},
	{startRune: '琼', py: "qiong"},
	{startRune: '秋', py: "qiu"},
	{startRune: '趋', py: "qu"},
	{startRune: '圈', py: "quan"},
	{startRune: '缺', py: "que"},
	{startRune: '裙', py: "qun"},
	{startRune: '然', py: "ran"},
	{startRune: '瓤', py: "rang"},
	{startRune: '饶', py: "rao"},
	{startRune: '惹', py: "re"},
	{startRune: '壬', py: "ren"},
	{startRune: '扔', py: "reng"},
	{startRune: '日', py: "ri"},
	{startRune: '戎', py: "rong"},
	{startRune: '揉', py: "rou"},
	{startRune: '茹', py: "ru"},
	{startRune: '软', py: "ruan"},
	{startRune: '蕊', py: "rui"},
	{startRune: '闰', py: "run"},
	{startRune: '若', py: "ruo"},
	{startRune: '撒', py: "sa"},
	{startRune: '腮', py: "sai"},
	{startRune: '三', py: "san"},
	{startRune: '桑', py: "sang"},
	{startRune: '搔', py: "sao"},
	{startRune: '瑟', py: "se"},
	{startRune: '森', py: "sen"},
	{startRune: '僧', py: "seng"},
	{startRune: '莎', py: "sha"},
	{startRune: '筛', py: "shai"},
	{startRune: '苫', py: "shan"},
	{startRune: '墒', py: "shang"},
	{startRune: '梢', py: "shao"},
	{startRune: '奢', py: "she"},
	{startRune: '砷', py: "shen"},
	{startRune: '声', py: "sheng"},
	{startRune: '师', py: "shi"},
	{startRune: '收', py: "shou"},
	{startRune: '蔬', py: "shu"},
	{startRune: '刷', py: "shua"},
	{startRune: '摔', py: "shuai"},
	{startRune: '栓', py: "shuan"},
	{startRune: '霜', py: "shuang"},
	{startRune: '谁', py: "shui"},
	{startRune: '吮', py: "shun"},
	{startRune: '说', py: "shuo"},
	{startRune: '斯', py: "si"},
	{startRune: '松', py: "song"},
	{startRune: '搜', py: "sou"},
	{startRune: '苏', py: "su"},
	{startRune: '酸', py: "suan"},
	{startRune: '虽', py: "sui"},
	{startRune: '孙', py: "sun"},
	{startRune: '蓑', py: "suo"},
	{startRune: '塌', py: "ta"},
	{startRune: '胎', py: "tai"},
	{startRune: '坍', py: "tan"},
	{startRune: '汤', py: "tang"},
	{startRune: '掏', py: "tao"},
	{startRune: '特', py: "te"},
	{startRune: '藤', py: "teng"},
	{startRune: '梯', py: "ti"},
	{startRune: '天', py: "tian"},
	{startRune: '挑', py: "tiao"},
	{startRune: '贴', py: "tie"},
	{startRune: '厅', py: "ting"},
	{startRune: '通', py: "tong"},
	{startRune: '偷', py: "tou"},
	{startRune: '凸', py: "tu"},
	{startRune: '湍', py: "tuan"},
	{startRune: '推', py: "tui"},
	{startRune: '吞', py: "tun"},
	{startRune: '拖', py: "tuo"},
	{startRune: '挖', py: "wa"},
	{startRune: '歪', py: "wai"},
	{startRune: '豌', py: "wan"},
	{startRune: '汪', py: "wang"},
	{startRune: '威', py: "wei"},
	{startRune: '瘟', py: "wen"},
	{startRune: '嗡', py: "weng"},
	{startRune: '挝', py: "wo"},
	{startRune: '巫', py: "wu"},
	{startRune: '昔', py: "xi"},
	{startRune: '瞎', py: "xia"},
	{startRune: '掀', py: "xian"},
	{startRune: '相', py: "xiang"},
	{startRune: '萧', py: "xiao"},
	{startRune: '楔', py: "xie"},
	{startRune: '薪', py: "xin"},
	{startRune: '星', py: "xing"},
	{startRune: '凶', py: "xiong"},
	{startRune: '休', py: "xiu"},
	{startRune: '墟', py: "xu"},
	{startRune: '轩', py: "xuan"},
	{startRune: '靴', py: "xue"},
	{startRune: '勋', py: "xun"},
	{startRune: '压', py: "ya"},
	{startRune: '焉', py: "yan"},
	{startRune: '殃', py: "yang"},
	{startRune: '邀', py: "yao"},
	{startRune: '椰', py: "ye"},
	{startRune: '一', py: "yi"},
	{startRune: '茵', py: "yin"},
	{startRune: '英', py: "ying"},
	{startRune: '哟', py: "yo"},
	{startRune: '拥', py: "yong"},
	{startRune: '幽', py: "you"},
	{startRune: '迂', py: "yu"},
	{startRune: '鸳', py: "yuan"},
	{startRune: '曰', py: "yue"},
	{startRune: '耘', py: "yun"},
	{startRune: '匝', py: "za"},
	{startRune: '栽', py: "zai"},
	{startRune: '咱', py: "zan"},
	{startRune: '赃', py: "zang"},
	{startRune: '遭', py: "zao"},
	{startRune: '责', py: "ze"},
	{startRune: '贼', py: "zei"},
	{startRune: '怎', py: "zen"},
	{startRune: '增', py: "zeng"},
	{startRune: '扎', py: "zha"},
	{startRune: '摘', py: "zhai"},
	{startRune: '瞻', py: "zhan"},
	{startRune: '樟', py: "zhang"},
	{startRune: '招', py: "zhao"},
	{startRune: '遮', py: "zhe"},
	{startRune: '珍', py: "zhen"},
	{startRune: '蒸', py: "zheng"},
	{startRune: '芝', py: "zhi"},
	{startRune: '中', py: "zhong"},
	{startRune: '舟', py: "zhou"},
	{startRune: '珠', py: "zhu"},
	{startRune: '抓', py: "zhua"},
	{startRune: '拽', py: "zhuai"},
	{startRune: '专', py: "zhuan"},
	{startRune: '桩', py: "zhuang"},
	{startRune: '椎', py: "zhui"},
	{startRune: '谆', py: "zhun"},
	{startRune: '捉', py: "zhuo"},
	{startRune: '兹', py: "zi"},
	{startRune: '鬃', py: "zong"},
	{startRune: '邹', py: "zou"},
	{startRune: '租', py: "zu"},
	{startRune: '钻', py: "zuan"},
	{startRune: '嘴', py: "zui"},
	{startRune: '尊', py: "zun"},
	{startRune: '昨', py: "zuo"},
}

// Common Level-2 / non-GB2312-L1 Han characters and preferred everyday readings in filenames.
var extraRunes = map[rune]string{
	'啰': "luo",
	'嗦': "suo",
	'嗯': "en",
	'玥': "yue",
	'沐': "mu",
	'祺': "qi",
	'梓': "zi",
	'宸': "chen",
	'睿': "rui",
	'雯': "wen",
	'怡': "yi",
	'萱': "xuan",
	'昊': "hao",
	'曦': "xi",
	'曜': "yao",
	'晟': "sheng",
	'煜': "yu",
	'焓': "han",
	'鑫': "xin",
	'淼': "miao",
	'焱': "yan",
	'垚': "yao",
	'囧': "jiong",
	'喵': "miao",
	'喔': "wo",
	'咔': "ka",
	'哒': "da",
	'咚': "dong",
	'咻': "xiu",
	'啦': "la",
	'呀': "ya",
	'嘛': "ma",
	'呗': "bei",
	'呃': "e",
	'噢': "o",
	'唉': "ai",
	'咦': "yi",
	'呦': "you",
	'嗨': "hai",
	'靓': "liang",
	'炫': "xuan",
	'酷': "ku",
	'魅': "mei",
	'琪': "qi",
	'瑶': "yao",
	'瑜': "yu",
	'瑾': "jin",
	'璇': "xuan",
	'璐': "lu",
	'岚': "lan",
	'岑': "cen",
	'斐': "fei",
	'旻': "min",
	'皓': "hao",
	'翀': "chong",
	'翊': "yi",
	'翡': "fei",
	'翠': "cui",
	'芙': "fu",
	'茉': "mo",
	'薇': "wei",
	'荻': "di",
	'筱': "xiao",
	'笙': "sheng",
	'箫': "xiao",
	'籁': "lai",
	'祎': "yi",
	'祯': "zhen",
	'禧': "xi",
	'茗': "ming",
	'菁': "jing",
	'萃': "cui",
	'萤': "ying",
	'鹭': "lu",
	'鲲': "kun",
	'麒': "qi",
	'麟': "lin",
	'黛': "dai",
	'拎': "lin",
}

func init() {
	enc := simplifiedchinese.GBK.NewEncoder()
	dec := simplifiedchinese.GBK.NewDecoder()

	var prev uint16
	for i := range gbLevel1Boundaries {
		b, err := enc.Bytes([]byte(string(gbLevel1Boundaries[i].startRune)))
		if err != nil || len(b) != 2 {
			panic(fmt.Sprintf("pinyin: encode boundary %q: %v", gbLevel1Boundaries[i].startRune, err))
		}
		code := uint16(b[0])<<8 | uint16(b[1])
		if i > 0 && code <= prev {
			panic(fmt.Sprintf("pinyin: out-of-order boundary %q (%04X <= %04X)", gbLevel1Boundaries[i].startRune, code, prev))
		}
		gbLevel1Boundaries[i].gbkCode = code
		prev = code
		internSyllable(gbLevel1Boundaries[i].py)
	}

	bIdx := 0
	for hi := 0xB0; hi <= 0xD7; hi++ {
		for lo := 0xA1; lo <= 0xFE; lo++ {
			if hi == 0xD7 && lo > 0xF9 {
				break
			}
			code := uint16(hi)<<8 | uint16(lo)
			for bIdx+1 < len(gbLevel1Boundaries) && code >= gbLevel1Boundaries[bIdx+1].gbkCode {
				bIdx++
			}
			out, err := dec.Bytes([]byte{byte(hi), byte(lo)})
			if err != nil {
				continue
			}
			r, _ := utf8.DecodeRune(out)
			if r >= cjkStart && r <= cjkEnd {
				cjkTable[r-cjkStart] = internSyllable(gbLevel1Boundaries[bIdx].py)
			}
		}
	}

	for r, py := range extraRunes {
		if r >= cjkStart && r <= cjkEnd {
			cjkTable[r-cjkStart] = internSyllable(py)
		}
	}
}

func internSyllable(py string) uint16 {
	if idx, ok := sylIndex[py]; ok {
		return idx
	}
	idx := uint16(len(syllables))
	syllables = append(syllables, py)
	sylIndex[py] = idx
	return idx
}

// HasHan reports whether s contains at least one Han ideograph or non-ASCII rune.
func HasHan(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			for _, r := range s[i:] {
				if unicode.Is(unicode.Han, r) {
					return true
				}
			}
			return false
		}
	}
	return false
}

// Lookup returns the lowercase Pinyin syllable for a single Han rune, if known.
func Lookup(r rune) (string, bool) {
	if r < cjkStart || r > cjkEnd {
		return "", false
	}
	idx := cjkTable[r-cjkStart]
	if idx == 0 {
		return "", false
	}
	return syllables[idx], true
}

// Convert extracts concatenated full Pinyin and first-letter initials for s.
// For pure ASCII or strings without convertible Han characters, hasHan is false
// and no allocations are performed.
func Convert(s string) (full string, initials string, hasHan bool) {
	asciiOnly := true
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			asciiOnly = false
			break
		}
	}
	if asciiOnly {
		return "", "", false
	}

	var fb strings.Builder
	var ib strings.Builder
	fb.Grow(len(s) * 2)
	ib.Grow(len(s))

	for _, r := range s {
		if py, ok := Lookup(r); ok {
			hasHan = true
			fb.WriteString(py)
			ib.WriteByte(py[0])
			continue
		}
		if r < 128 {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			fb.WriteByte(byte(r))
			ib.WriteByte(byte(r))
			continue
		}
		lr := unicode.ToLower(r)
		fb.WriteRune(lr)
		ib.WriteRune(lr)
	}
	if !hasHan {
		return "", "", false
	}
	return fb.String(), ib.String(), true
}
