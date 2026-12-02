"""Decode recognized plugin payloads without loading a plugin or changing the FLP."""
import base64
import math
import re
import struct
import xml.etree.ElementTree as ET
import zlib
import json

LIMIT = 16 * 1024 * 1024
NUMBER = rb'[-+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?'
LENGTH = re.compile(rb'([1-9][0-9]{0,2}) ')
NUMERIC = re.compile(NUMBER + rb'(?= |$)')
KEY = re.compile(rb'[A-Za-z_][A-Za-z0-9_ .#():+&/,!\-]*')
SHAPES = ('Bell','Low Shelf','Low Cut','High Shelf','High Cut','Notch','Band Pass','Tilt Shelf','Flat Tilt','All Pass')


def u32(b, i=0):
    return struct.unpack_from('<I', b, i)[0]


def text(b):
    return b.rstrip(b'\0').decode('utf-8', 'replace')


def scalar(s):
    if re.fullmatch(r'[-+]?\d+', s) and len(s) < 20:
        return int(s)
    if re.fullmatch(NUMBER, s.encode('utf-8')):
        num = float(s)
        if math.isfinite(num):
            return num
    return s


def numbers(b, start, count):
    if count > 32768 or start + count * 4 > len(b):
        return None
    values = struct.unpack_from('<' + str(count) + 'f', b, start)
    if not all(math.isfinite(x) for x in values):
        return None
    return list(values)


def vst3_sections(b):
    if len(b) < 92 or struct.unpack_from('<4I', b) != (1, 1, 64, 0):
        return {}
    off, result = 80, {}
    while off < len(b):
        if len(b)-off < 12:
            return {}
        kind, size = struct.unpack_from('<IQ', b, off)
        off += 12
        if kind in result or size > len(b)-off:
            return {}
        result[kind] = (off, b[off:off+size])
        off += size
    return result if 3 in result else {}


def xml_object(root):
    node = {'tag': root.tag}
    if root.attrib:
        node['attributes'] = {k: scalar(v) for k,v in root.attrib.items()}
    if root.text and root.text.strip():
        node['text'] = scalar(root.text.strip())
    if len(root):
        node['children'] = [xml_object(x) for x in root]
    return node


def xml_exact(b):
    if b'<!DOCTYPE' in b or b'<!ENTITY' in b:
        return None
    try:
        return ET.fromstring(b)
    except (ValueError, ET.ParseError):
        return None


def xml_embedded(b):
    start = b.find(b'<?xml')
    if start < 0:
        return None
    m = re.match(rb'<\?xml[^?]*\?>\s*<([A-Za-z0-9_.:-]+)\b', b[start:])
    if m is None:
        return None
    end_tag = b'</'+m[1]+b'>'
    end = b.find(end_tag, start+m.end())
    if end < 0:
        return xml_exact(b[start:].rstrip(b'\0'))
    return xml_exact(b[start:end+len(end_tag)])


def juce_xml(b):
    at = b.find(b'VC2!')
    if at < 0 or len(b)-at < 8:
        return None
    n = u32(b, at+4)
    if n > len(b)-at-8:
        return None
    return xml_exact(b[at+8:at+8+n])


def zlib_blocks(b):
    found, last_end = [], 0
    for m in re.finditer(rb'\x78[\x01\x5e\x9c\xda]', b):
        if m.start() < last_end:
            continue
        try:
            dec = zlib.decompressobj()
            output = dec.decompress(b[m.start():], LIMIT)
            if dec.eof and len(output) >= 16:
                last_end = len(b)-len(dec.unused_data)
                found.append((m.start(), last_end-m.start(), output))
        except zlib.error:
            continue
    return found


class ValueTree:
    # Implements the JUCE stream framing. Unknown value types are preserved.
    def __init__(self, data):
        self.data, self.pos = data, 0

    def take(self, n):
        if n < 0 or n > len(self.data)-self.pos:
            raise ValueError('truncated tree')
        v = self.data[self.pos:self.pos+n]
        self.pos += n
        return v

    def integer(self):
        tag = self.take(1)[0]
        if tag > 4:
            raise ValueError('invalid stream count')
        return int.from_bytes(self.take(tag), 'little')

    def name(self):
        end = self.data.find(b'\0', self.pos)
        if end < 0 or end-self.pos > 4096:
            raise ValueError('unterminated tree key')
        return self.take(end-self.pos+1)[:-1].decode('utf-8')

    def var(self, depth):
        n = self.integer()
        if not n:
            return None
        raw = self.take(n)
        kind, data = raw[0], raw[1:]
        if kind in (2,3) and not data:
            return kind == 2
        if (kind,len(data)) in ((1,4),(4,8),(6,8)):
            v = struct.unpack({1:'<i',4:'<d',6:'<q'}[kind], data)[0]
            if not isinstance(v, float) or math.isfinite(v):
                return v
        if kind == 5 and data.endswith(b'\0'):
            return text(data)
        if kind == 7 and depth < 64:
            values = ValueTree(data)
            count = values.integer()
            if count > len(data):
                raise ValueError('array count')
            return [values.var(depth+1) for _ in range(count)]
        return {'tag':kind, 'base64':base64.b64encode(data).decode('ascii')}

    def node(self, depth=0):
        if depth > 64:
            raise ValueError('tree depth')
        name = self.name()
        if not name:
            raise ValueError('empty tree tag')
        count = self.integer()
        if count > 50000:
            raise ValueError('property count')
        props = {}
        for _ in range(count):
            key = self.name()
            props[key] = self.var(0)
        count = self.integer()
        if count > 50000:
            raise ValueError('child count')
        children = [self.node(depth+1) for _ in range(count)]
        return {'type':name, 'properties':props, 'children':children}


def juce_tree(b):
    dec = ValueTree(b)
    try:
        root = dec.node()
    except (ValueError, UnicodeError, RecursionError):
        return None
    return root if not b[dec.pos:].strip(b'\0') else None


def juce_private(b):
    for match in re.finditer(rb'JUCEPrivateData\0',b):
        try:
            candidate=ValueTree(b[match.start():]).node()
        except (ValueError,UnicodeError,RecursionError):
            continue
        if candidate['type']=='JUCEPrivateData' and candidate['properties']:
            return candidate['properties']
    return None


def arturia(b):
    signature = rb'22 serialization::archive [0-9]+ 0 7 0 7 '
    m = re.match(signature,b)
    if not m:
        return None
    def sized(at):
        match = re.match(rb'([0-9]{1,6}) ',b[at:at+8])
        if not match:
            return '',at
        start = at+match.end()
        end = start+int(match[1])
        if end>len(b) or (end<len(b) and b[end]!=32):
            return '',at
        return text(b[start:end]),end+1
    preset,end = sized(m.end())
    bank,_ = sized(end)
    original = {}
    for key in ('OriginalPresetName','OriginalPackName','ALVersionFirst','ALVersionLast'):
        token = key.encode()
        t = re.search(rb'(?<= )'+str(len(token)).encode()+rb' '+token+rb' ',b)
        if t:
            original[key] = sized(t.end())[0]
    groups, cursor = [],0
    while cursor < len(b):
        first = LENGTH.search(b,cursor)
        if not first:
            break
        pos = first.start()
        if pos and b[pos-1] != 32:
            cursor = first.end()
            continue
        values = {}
        while pos < len(b):
            length = LENGTH.match(b,pos)
            if not length:
                break
            end = length.end()+int(length[1])
            key = b[length.end():end]
            if end >= len(b) or b[end]!=32 or not KEY.fullmatch(key):
                break
            val = NUMERIC.match(b,end+1)
            if not val:
                break
            values[key.decode('ascii')] = scalar(val[0].decode('ascii'))
            pos = val.end()+1
        if len(values)>=8:
            groups.append({'component_offset':first.start(),'values':values})
        cursor = max(pos,first.end())
    param_count = sum(len(x['values']) for x in groups)
    return {'format':'Arturia named archive values','preset_name':preset,'bank':bank,
            'header_metadata':original,'parameter_groups':groups,'parameter_count':param_count,
            'midi_configuration':xml_object(root) if (root:=xml_embedded(b)) is not None else None}


def pro_q(data):
    at = data.find(b'FFBS')
    if at < 0 or len(data)-at<12:
        return None
    version,count = struct.unpack_from('<II',data,at+4)
    vals = numbers(data,at+12,count) if count in (576,600) else None
    if version != 1 or vals is None:
        return None
    bands = []
    for i in range(24):
        row = vals[23*i:23*i+23]
        if row[0]<0.5 or not 1<=row[2]<=20:
            continue
        shape = int(row[5])
        bands.append({'band':i+1, 'enabled':row[1]>=0.5, 'frequency_hz':round(2**row[2],4),
                      'gain_db':round(row[3],5), 'q_control_raw':row[4],
                      'shape':SHAPES[shape] if 0<=shape<len(SHAPES) and row[5]==shape else None,
                      'shape_raw':row[5],'slope_raw':row[6], 'placement_raw':row[7],
                      'parameter_start_index': i*23, 'extra_band_values_raw':row[8:]})
    return {'format':'FabFilter FFBS','version':version,'bands':bands,'values_by_index':vals}


def fabfilter_ffbs(data):
    # Other FabFilter plugins store an ordered float bank as well. Without the
    # plugin's parameter map these are values by position, not named knobs.
    if not data.startswith(b'FFBS') or len(data)<12:
        return None
    version,count = struct.unpack_from('<II',data,4)
    if version != 1 or count == 0 or count > 32768 or 12+count*4 > len(data):
        return None
    values = numbers(data,12,count)
    if values is None:
        return None
    return {'format':'FabFilter FFBS ordered values','version':version,
            'value_count':count,'values_by_index':values,
            'unmapped_trailing_bytes':data[12+count*4:].hex()}


def fabfilter_other(b):
    if not b.startswith(b'FabF') or len(b)<20:
        return None
    n = u32(b,8)
    if n>len(b)-20:
        return None
    step=12+n
    kind,count = b[step:step+4], u32(b,step+4)
    states=numbers(b,step+8,count)
    if states is None:
        return None
    return {'format':'FabFilter FabF','preset_name':text(b[12:step]),'version':u32(b,4),
            'block_marker_hex':kind.hex(),'values_by_index':states}


def fab_q_preset(b):
    pos=b.find(b'FQ4p\x03\0\0\0')
    if pos<0 or len(b)-pos<12:
        return None
    length=u32(b,pos+8)
    if 0<length<=512 and length<=len(b)-pos-12:
        return text(b[pos+12:pos+12+length])
    return None


def native(name,b):
    if name=='Fruity Stereo Enhancer' and len(b)==24:
        pan,vol,sep,phase,pos,inv=struct.unpack('<6i',b)
        return {'format':'FL native', 'pan_raw':pan,'volume_raw':vol,'stereo_separation_raw':sep,
                'phase_offset_raw':phase,'effect_position':{0:'pre',1:'post'}.get(pos,pos),
                'phase_inversion':{0:'none',1:'left',2:'right'}.get(inv,inv)}
    if name=='Fruity Blood Overdrive' and len(b) in (32,36):
        names=('pre_band_raw','color_raw','pre_amp_raw','x100_raw','post_filter_raw','post_gain_raw','reserved_1','reserved_2')
        return {'format':'FL native',**dict(zip(names,struct.unpack('<8I',b[-32:])))}
    if name == 'Fruity Parametric EQ 2' and len(b) == 354 and u32(b) == 7:
        def eq_group(off):
            gains, freqs, widths, shapes, orders = (
                struct.unpack_from('<7'+word,b,off+i*28) for i,word in enumerate('iIIIi')
            )
            return {
                'bands':[{'band':i+1, 'gain_raw':g,'frequency_raw':h,'bandwidth_raw':w,
                          'shape_code':s,'order_raw':o}
                         for i,(g,h,w,s,o) in enumerate(zip(gains,freqs,widths,shapes,orders))],
                'main_level_raw':struct.unpack_from('<i',b,off+140)[0]
            }
        names = ('muted_bands_mask','monitor_input_code','shift_solo_code','pivot_slope_code',
                 'frequency_precision_code','time_smoothing_code','histogram_range_code','heatmap_position_code',
                 'minimum_phase_modulation_speed_code')
        flags = ('linear_phase','enhanced_high_quality','phase_rotation','band_solo_on_shift',
                 'inherit_bandwidth_on_shift','heatmap','histogram','average')
        return {'format':'FL Parametric EQ 2 fields', 'state_version':7,
                'active':eq_group(4), 'spare':eq_group(148),
                'high_quality_oversampling':bool(u32(b,292)), 'high_precision_heatmap':bool(u32(b,296)),
                'view_band_tokens':bool(b[300]), 'monitor_mode_code':u32(b,301),
                'heatmap_frequency_mode_raw':u32(b,305),'linear_phase_code':u32(b,309),
                'linear_phase_modulation_speed_code':u32(b,313),
                'flags':dict(zip(flags,(bool(b[317]&(1<<i)) for i in range(8)))),
                **dict(zip(names,struct.unpack_from('<9I',b,318)))}
    if len(b)>4096:
        return None
    return {'format':'FL native fields by offset','words_i32':list(struct.unpack_from('<'+str(len(b)//4)+'i',b)),
            'unmapped_trailing_bytes':b[(len(b)//4)*4:].hex()}


def plugin(name, wrapper_state, component, controller):
    if name=='FabFilter Pro-Q 4':
        decoded=pro_q(component) or pro_q(wrapper_state)
        if decoded:
            decoded['preset_name']=fab_q_preset(controller) or fab_q_preset(wrapper_state)
            return decoded
    if name in ('FabFilter Pro-MB','FabFilter Pro-L 2'):
        return fabfilter_other(component)
    if name.startswith('FabFilter '):
        decoded = fabfilter_ffbs(component)
        if decoded:
            return decoded
    if component.startswith(b'22 serialization::archive '):
        return arturia(component)
    if name=='RC-20 Retro Color':
        fields=component.split(b'\0\0',1)[0].split(b'\0')
        if len(fields)%2==0 and len(fields)>20 and all(KEY.fullmatch(k) for k in fields[::2]):
            pairs={text(k):scalar(text(v)) for k,v in zip(fields[::2],fields[1::2])}
            preset = pairs.get('SelectedPreset')
            if isinstance(preset, str):
                preset = preset.removesuffix('.RC20Preset__app')
            return {'format':'XLN null-delimited state','preset_name':preset, 'values':pairs}
    if (root:=juce_xml(component)) is not None:
        params = dict(root.attrib)
        preset = next((params[k] for k in ('presetName','PresetName') if params.get(k)),None)
        if preset is None and (child:=root.find('.//Presets')) is not None:
            preset=child.get('PresetName')
        if preset is None and params.get('presetPath'):
            preset=params['presetPath'].split('\\')[-1].split('/')[-1]
        return {'format':'JUCE XML','preset_name':preset,'state':xml_object(root)}
    if name in ('Ozone 11 Dynamics','Guitar Rig 7','ShaperBox 3'):
        blocks=[]
        preset=None
        for offset,zsize,value in zlib_blocks(component):
            rec={'component_offset':offset,'compressed_bytes':zsize,'uncompressed_bytes':len(value)}
            if value.startswith(b'{'):
                try:
                    rec['json']=json.loads(value)
                except (ValueError,UnicodeError):
                    continue
            elif value.startswith(b'PluginState\0') and (tree:=juce_tree(value)) is not None:
                rec['tree']=tree
                preset=tree['properties'].get('ProgramName') or preset
            elif (xml:=xml_embedded(value)) is not None:
                rec['xml']=xml_object(xml)
                if xml.tag=='soundinfo':
                    preset=xml.findtext('./properties/name') or preset
            else:
                continue
            blocks.append(rec)
        if blocks:
            return {'format':'vendor zlib chunks','preset_name':preset,'decoded_chunks':blocks}
    if name in ('JUNO-106','D-50','Fresh Air'):
        hints=[
            text(s) for s in re.findall(rb'[ -~]{6,}',component)
            if len(s)<192 and re.search(rb'[A-Za-z]{4}',s)
        ]
        data = {'format':'opaque vendor data','candidate_text_strings':hints,
                'decoder_note':'Numeric mappings to UI controls are unverified.'}
        if name == 'JUNO-106' and len(component) >= 20 and (len(component)-4)%8 == 0:
            pairs=list(struct.iter_unpack('>II',component[4:]))
            if struct.unpack_from('>I',component)[0] == len(component)-4 and all(k>0 for k,_ in pairs):
                data['address_value_pairs_raw']=pairs
                data['format']='Roland address/value state'
        if name == 'D-50' and len(component) >= 20 and len(component)%4 == 0:
            words=list(struct.unpack('>'+str(len(component)//4)+'I',component))
            count=words[2]
            if words[0] == len(component)-4 and 0<count<=(len(words)-3)//2:
                pairs=list(zip(words[3:3+2*count:2],words[4:3+2*count:2]))
                if [k for k,_ in pairs]==list(range(1,count+1)):
                    data['first_parameter_bank_raw']=pairs
                    data['following_words_u32_be']=words[3+2*count:]
                    data['format']='Roland parameter bank'
        if name == 'Fresh Air':
            file = next((hint for hint in hints if hint.endswith('.epf')), None)
            if file:
                data['preset_name'] = file.removesuffix('.epf')
                marker = file.encode()
                end = component.find(marker)+len(marker)
                if len(component)-end>=13 and component[end] in (0,1) and component[end+1:end+5] in (b'\0\0\0\0',b'\x01\0\0\0'):
                    values=numbers(component,end+5,2)
                    if values is not None and all(0<=x<=1 for x in values):
                        data['stored_pair_after_preset_reference_raw'] = values
                        data['preset_reference_flag_raw'] = component[end]
                        data['format'] = 'Fresh Air preset reference + raw values'
        return data
    return None
