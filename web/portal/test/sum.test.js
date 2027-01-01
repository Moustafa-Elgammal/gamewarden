import assert from 'node:assert/strict';
import { test } from 'node:test';
import { add, minus, plus, showSum } from '../src/sum.ts';

const from = (json) => add(JSON.parse(json)); // as it comes from the gateway
test('exact as long as a browser counts exactly', () => {
  assert.equal(showSum(from('[]')), '0');
  assert.equal(showSum(from('[1200, 34]')), '1,234');
  assert.equal(showSum(from('[9007199254740991]')), '9,007,199,254,740,991');
  assert.equal(showSum(minus(from('[5]'), from('[7]')), true), '-2');
  assert.equal(showSum(minus(from('[7]'), from('[5]')), true), '+2');
  assert.equal(showSum(minus(from('[7]'), from('[7]')), true), '0');
});
test('a rounded number never looks exact', () => {
  const most = from('[9223372036854775807]');
  assert.equal(showSum(most), 'about 9.22 quintillion');
  assert.equal(showSum(from('[9007199254740991, 1]')), 'about 9.01 quadrillion');
  assert.equal(showSum(from('[9007199254740993]')), 'about 9.01 quadrillion');
  assert.equal(showSum(plus(from('[9007199254740991]'), 9)), 'about 9.01 quadrillion');
  assert.equal(showSum(minus(most, from('[5]')), true), 'about +9.22 quintillion');
  assert.equal(showSum(minus(from('[5]'), most), true), 'about -9.22 quintillion');
  assert.equal(showSum(minus(most, from('[9223372036854775000]')), true), 'unknown');
  assert.equal(showSum(minus(most, from('[9007199254740993, 9214364837600034816]')), true), 'unknown');
});
