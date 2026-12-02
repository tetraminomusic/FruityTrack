"""Combine the FL Multitack inventory and event stream with saved state decoders."""
from collections import Counter, defaultdict
from pathlib import Path
import argparse
import hashlib
import json
import shutil
import struct
import subprocess

from decode_states import juce_private, native, plugin, text, vst3_sections
from flread import read_fl


def hash_bytes(b):
    return hashlib.sha256(b).hexdigest()


def json_file(path, data):
    with path.open('w', encoding='utf-8') as stream:
        json.dump(data, stream, ensure_ascii=False, indent=2, allow_nan=False)
        stream.write('\n')


def wrapper_blocks(data):
    off, blocks = 4, []
    while off < len(data):
        if len(data)-off < 12:
            raise ValueError('truncated Wrapper chunk')
        kind, length = struct.unpack_from('<IQ', data, off)
        off += 12
        if length > len(data)-off:
            raise ValueError('invalid Wrapper chunk length')
        blocks.append((kind, off, data[off:off+length]))
        off += length
    return blocks


def preset_index(path):
    index = defaultdict(list)
    bones = []
    for p in sorted(path.rglob('*')):
        if p.is_symlink() or not p.is_file() or p.suffix.lower() not in ('.fst','.fsc'):
            continue
        data = p.read_bytes()
        rel = p.relative_to(path).as_posix()
        item={'path':rel,'bytes':len(data),'sha256':hash_bytes(data)}
        bones.append(item)
        if p.suffix.lower()=='.fst':
            try:
                for event, body in read_fl(data, {213}):
                    if event == 213 and body:
                        index[hash_bytes(body)].append(rel)
            except ValueError as exc:
                item['parse_warning']=str(exc)
    return index,bones


def classify(sett):
    if sett is None or sett['format'] in ('FL native fields by offset','opaque vendor data'):
        return 'raw'
    if sett['format'] in ('FabFilter FabF','FabFilter FFBS ordered values','Fresh Air preset reference + raw values','Roland address/value state','Roland parameter bank'):
        return 'partial'
    return 'structured'


def export(project,bones_path,inventory,output,reference_bones=False):
    output.mkdir()
    raw = output/'raw'
    raw.mkdir()
    project_data = project.read_bytes()
    events = read_fl(project_data,{201,212,213})
    project_sha256 = hash_bytes(project_data)
    del project_data
    if not events:
        raise ValueError('no FLP events')
    bones_by_state, bones = preset_index(bones_path)
    bones_root = '../project-bones' if reference_bones else 'project-bones'
    if not reference_bones:
        copies = output/bones_root
        copies.mkdir()
        for record in bones:
            rel = Path(record['path'])
            target = copies/rel
            target.parent.mkdir(parents=True,exist_ok=True)
            shutil.copyfile(bones_path/rel,target)

    # The seven-bit track address was checked against the FL 21 Mixer FSTs.
    # Preserve the raw mixer values on builds with a different address layout.
    legacy_address = inventory.get('fl_version','').startswith('21.')
    raw_mixer = inventory.get('mixer_values_raw',[])
    mixer_params = defaultdict(dict)
    if legacy_address:
        for v in raw_mixer:
            track = (v['address_raw']>>6)&127
            slot = v['address_raw']&63
            mixer_params[track][(v['id'],slot)] = v['value_raw']

    def save_raw(data, suffix='bin'):
        if not data:
            return None
        digest = hash_bytes(data)
        path = raw/f'{digest}.{suffix}'
        if not path.exists():
            path.write_bytes(data)
        return {'path':path.relative_to(output).as_posix(),'bytes':len(data),'sha256':digest}

    results = []
    details = output/'instances'
    details.mkdir()
    def instance(p, location):
        source_index = p.get('state_event_index')
        jacket={k:v for k,v in p.items() if k not in ('state_event_index','state_bytes','state_sha256','parameters')}
        record={'id':location['id'],'location':location,'plugin':jacket,
                'flp_state_event':source_index, 'raw_state':None,
                'bones_with_identical_state':[], 'settings_status':'missing', 'settings':None}
        if source_index is None:
            return record
        eid,data = events[source_index]
        digest = hash_bytes(data)
        if eid!=213 or digest!=p['state_sha256']:
            raise ValueError(f'FLP and metadata mismatch for event {source_index}')
        record['raw_state']=save_raw(data,'flp-plugin-state')
        record['bones_with_identical_state']=bones_by_state[digest]
        if not data:
            return record
        for at in range(source_index-1, max(-1,source_index-20), -1):
            code, state = events[at]
            if code in (64,98,201):
                break
            if code!=212:
                continue
            record['fl_plugin_wrapper_event']={'index':at,'raw':save_raw(state,'flp-wrapper-state')}
            if len(state)>=18:
                flags=struct.unpack_from('<H',state,16)[0]
                record['fl_plugin_wrapper_event']['flags_raw']=flags
                record['fl_plugin_wrapper_event']['smart_disable']=bool(flags&32)
                record['fl_plugin_wrapper_event']['threaded_processing']=bool(flags&64)
            break
        parts={}
        if p.get('internal_name')=='Fruity Wrapper':
            try:
                all_chunks=wrapper_blocks(data)
            except ValueError as exc:
                record['settings_status']='raw'
                record['decoder_warning']=str(exc)
                return record
            parts={tag:value for tag,_,value in all_chunks}
            record['wrapper_chunks']=[
                {'code':tag,'offset_in_raw_state':off,'bytes':len(value)} for tag,off,value in all_chunks
            ]
            if len(parts.get(52,b''))==16:
                record['vst3_class_id_guid_le_hex']=parts[52].hex()
            if 51 in parts:
                record['vst2_fourcc']=text(parts[51][::-1])
            if len(parts.get(1,b''))>=12:
                a,b,c=struct.unpack_from('<iiI',parts[1])
                record['wrapper_midi']={'input_port':a,'output_port':b,'pitch_bend_range':c}
            w=parts.get(53,b'')
            b = vst3_sections(w) if record['plugin'].get('format')=='VST3' else {}
            if b:
                section_names={3:'component_state',2:'controller_state',4:'host_parameter_ids'}
                record['vst3_sections']=[]
                for tag,(offset,chunk) in b.items():
                    section={'code':tag,'kind':section_names.get(tag,'unknown'),'offset_in_wrapper_state':offset,'bytes':len(chunk)}
                    if tag==4 and len(chunk)>=4 and len(chunk)==4+4*int.from_bytes(chunk[:4],'little'):
                        count=int.from_bytes(chunk[:4],'little')
                        section['ids_in_saved_order']=list(struct.unpack_from('<'+str(count)+'I',chunk,4))
                    if tag in (2,3) and chunk:
                        section['raw']=save_raw(chunk,'vst3-state')
                    record['vst3_sections'].append(section)
            component=b.get(3,(0,b''))[1]
            controller=b.get(2,(0,b''))[1]
            try:
                settings=plugin(p.get('name',''),w,component,controller)
                if component and (private:=juce_private(component)):
                    record['juce_host_state']=private
            except (ValueError, OverflowError, RecursionError, struct.error) as exc:
                settings=None
                record['decoder_warning']=str(exc)
        else:
            settings=native(p.get('name',''),data)
        if p.get('parameters'):
            record['named_parameters_from_flp']=p['parameters']
            if settings is None:
                settings={'format':'FL Multitack named parameters',
                          'preset_name':p.get('preset'),'parameters':p['parameters'],
                          'parameter_count':len(p['parameters'])}
        record['settings_status']=classify(settings)
        record['settings']=settings
        return record

    by_chan={}
    for channel in inventory['channels']:
        p=channel.get('plugin')
        if not p:
            continue
        location={k:v for k,v in channel.items() if k in ('id','name','enabled','mixer_target','pan_raw','volume_raw')}
        location['channel_id']=location['id']
        location.update(id=f"channel-{channel['id']:03}", area='channel_rack')
        rec=instance(p,location)
        results.append(rec)
        by_chan[channel['id']]=rec['id']

    chains=[]
    for track in inventory['mixer']:
        i=track['file_order']
        mv=mixer_params[i]
        name=track.get('name') or (('Master' if i==0 else f'Insert {i}' if i<=125 else 'Current')
                                   if legacy_address else f'Mixer, file order {i}')
        chain={'mixer_file_order':i,'mixer_track':i if legacy_address else None,'name':name,'enabled':track['enabled'],'effects_enabled':track['effects_enabled'],
               'fader_raw':mv.get((192,0)),'pan_raw':mv.get((193,0)),
               'stereo_separation_raw':mv.get((194,0)),'sends_active_indices_raw':track.get('active_route_indices_raw',[]),
               'slots':[]}
        for slot in track.get('effects',[]):
            s=slot['slot_index']
            wet=mv.get((1,s))
            en=mv.get((0,s))
            loc={'id':f'mixer-{i:03}-slot-{s+1:02}','area':'mixer','mixer_file_order':i,
                 'mixer_track':i if legacy_address else None,'track_name':name,
                 'slot':s+1,'slot_index_zero_based':s,'volume_raw':chain['fader_raw'],'pan_raw':chain['pan_raw'],
                 'insert_enabled':track['enabled'],'insert_effects_enabled':track['effects_enabled'],
                 'slot_enabled':None if en is None else bool(en),'slot_mix_raw':wet,'slot_mix_ratio':None if wet is None else wet/12800}
            record=instance(slot['plugin'],loc)
            results.append(record)
            chain['slots'].append({'id':record['id'],'name':record['plugin'].get('name') or record['plugin'].get('internal_name') or 'Unknown',
                                   'slot':s+1,'enabled':loc['slot_enabled'],'mix_ratio':loc['slot_mix_ratio']})
        chains.append(chain)
    summary=Counter(x['settings_status'] for x in results)
    names=Counter(x['plugin'].get('name') or x['plugin'].get('internal_name') or 'Unknown' for x in results)
    entries=[]
    for p in results:
        setting=p['settings'] or {}
        row={key:p[key] for key in ('id','location','plugin','settings_status','raw_state','bones_with_identical_state')}
        row['preset_name']=setting.get('preset_name')
        row['storage_format']=setting.get('format')
        row['details']='instances/'+p['id']+'.json'
        json_file(output/row['details'],p)
        if 'bands' in setting:
            row['used_eq_bands']=len(setting['bands'])
        if 'parameter_count' in setting:
            row['saved_named_parameter_count']=setting['parameter_count']
        if 'named_parameters_from_flp' in p:
            row['named_parameters_from_flp_count']=len(p['named_parameters_from_flp'])
        entries.append(row)
    src={'flp':project.name,'fl_version':inventory['fl_version'],'sha256':project_sha256}
    common={'schema_version':1,'source':src,'project_bones_root':bones_root,
            'counts':{'instances':len(results),'generators':len(by_chan),'effects':len(results)-len(by_chan),
                      'plugin_families':len(names),'decode_status':summary},
            'counts_by_plugin':dict(sorted(names.items()))}
    json_file(output/'plugins.json',{**common,'instances':results})
    json_file(output/'index.json',{**common,'instances':entries})
    json_file(output/'mixer.json',{'tracks':chains,'mixer_values_raw':raw_mixer,'mapped_legacy_mixer_addresses':legacy_address})
    a=[{'channel_id':x['id'],'name':x.get('name'),'points':x['automation_points']} for x in inventory['channels']
       if 'automation_points' in x]
    automation_ids={v['channel_id'] for v in a}
    clips=[{'arrangement':x.get('name'),'clips':[c for c in x['clips']
           if c['kind']=='channel' and c['source_id'] in automation_ids]}
           for x in inventory['arrangements']]
    ef=[{'pattern_id':p['id'],'name':p.get('name'),'events':p['event_automation']} for p in inventory['patterns']
        if 'event_automation' in p]
    json_file(output/'automation.json',{'ppq':inventory['ppq'],'channels':a,'playlist':clips,
                                       'links_raw':inventory.get('automation_links_raw',[]),'pattern_events':ef})
    json_file(output/'bones-index.json',{'root':bones_root,'files':bones})
    return summary, names


if __name__=='__main__':
    args=argparse.ArgumentParser()
    args.add_argument('flp',type=Path)
    args.add_argument('bones',type=Path)
    args.add_argument('output',type=Path)
    args.add_argument('--inventory',type=Path,help='existing UTF-8 JSON from FL Multitack -inspect')
    args.add_argument('--reference-bones',action='store_true',help='reference a sibling project-bones directory')
    ns=args.parse_args()
    if ns.inventory:
        metadata=json.loads(ns.inventory.read_bytes())
    else:
        app=Path(__file__).resolve().parents[2]
        parsed=subprocess.run(['go','run','.','-inspect',str(ns.flp.resolve())],
                              cwd=app,stdout=subprocess.PIPE,check=True)
        metadata=json.loads(parsed.stdout)
    export(ns.flp,ns.bones,metadata,ns.output,ns.reference_bones)
