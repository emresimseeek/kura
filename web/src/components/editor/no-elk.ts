/** Stands in for the ELK layout, which is left out. The settings in draw-diagram never choose it. */
export default class NoElk {
  constructor() {
    throw new TypeError("The ELK layout is not part of this build");
  }
}
