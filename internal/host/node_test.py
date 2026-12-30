import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
import node


class NodeTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.marker = self.root/'low'
        self.stops = []
        self.sample = ('battery', [10])

    def step(self, t, cfg=node.DEFAULTS):
        node.guard(cfg, lambda: self.sample, t, self.marker, lambda:self.stops.append(t))

    def test_low(self):
        for t in range(0,61,10):
            self.step(t)
        self.assertEqual(self.stops,[60])

    def test_cancel(self):
        for source in [('AC',[9]),('unknown',[]),('battery',[10,70]),('battery',[11])]:
            self.sample = ('battery',[10])
            for t in range(0,60,10):
                self.step(t)
            self.sample = source
            self.step(60)
            self.assertFalse(self.marker.exists())
        self.assertEqual(self.stops,[])

    def test_gap_and_disabled(self):
        self.step(0)
        self.step(61)
        for t in range(70,140,10):
            self.step(t,dict(node.DEFAULTS,shutdownOnLowBattery=False))
        self.assertEqual(self.stops,[])

    def test_final_ac_check(self):
        for t in range(0,60,10):
            self.step(t)
        samples = iter([self.sample,('AC',[10])])
        node.guard(node.DEFAULTS,lambda:next(samples),60,self.marker,lambda:self.fail('shutdown'))
        self.assertFalse(self.marker.exists())

    def test_sensor(self):
        bat = self.root/'BAT0'
        bat.mkdir()
        (bat/'type').write_text('Battery')
        (bat/'capacity').write_text('8')
        (bat/'status').write_text('Discharging')
        self.assertTrue(node.low(node.DEFAULTS,node.power(self.root)))
        ac = self.root/'AC'
        ac.mkdir()
        (ac/'online').write_text('1')
        self.assertFalse(node.low(node.DEFAULTS,node.power(self.root)))
        (bat/'scope').write_text('Device')
        self.assertEqual(node.power(self.root),('AC',[]))

    def test_boot(self):
        with patch.object(node,'RUN',self.root), patch.object(node,'inspect') as check, \
             patch.object(node,'notify') as notify, patch.object(node,'power',return_value=('AC',[])), \
             patch.object(node,'read',side_effect=lambda p: '400 0' if p.name=='uptime' else p.read_text() if p.exists() else ''):
            check.side_effect=[(False,[]) ,(False,[]),(True,[]),(True,[])]
            for _ in range(4):
                node.main('boot')
            self.assertEqual(notify.call_count,2)
            self.assertTrue((self.root/'complete').exists())

    def test_gateway(self):
        source = (Path(__file__).parent.parent/'gateway/gateway.sh').read_text()
        code = source.split("<<'WATCH'\n",1)[1].split('\nWATCH\n',1)[0]
        scope = {'__name__':'watch'}
        exec(code, scope)
        step = scope['transition']
        reports = []
        state = {}
        for t in (0,90,179,180,210):
            state = step(state,'offline',t,reports.append)
        self.assertEqual(len(reports),1)
        self.assertEqual(step(state,'',240,reports.append),{})
        self.assertEqual(len(reports),2)
        with self.assertRaises(OSError):
            step({'since':0},'offline',190,lambda m: (_ for _ in ()).throw(OSError()))


if __name__ == '__main__':
    unittest.main()
